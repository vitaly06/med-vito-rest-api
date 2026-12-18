package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"med-vito/api-go/internal/config"
	mailpkg "med-vito/api-go/internal/pkg/mail"
	"med-vito/api-go/internal/pkg/sms"
	"med-vito/api-go/internal/repository"
)

var reviewAllowedRatings = []float64{1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5}

const reviewAIPrompt = `Ты модератор отзывов. Верни JSON:
{
  "decision": "APPROVED|MANUAL|DENIED",
  "reason": "краткая причина",
  "flags": {
    "profanity": "OK|SUSPICIOUS|VIOLATION",
    "spam": "OK|SUSPICIOUS|VIOLATION",
    "fake_template": "OK|SUSPICIOUS|VIOLATION"
  }
}
Правила:
- Явная нецензурщина, оскорбления, угрозы => DENIED.
- Спам/мусорный текст/реклама контактов => DENIED.
- Шаблонный фейковый отзыв без фактов => MANUAL.
- Нормальный отзыв => APPROVED.
Ответ строго JSON без markdown.`

func isAllowedReviewRating(r float64) bool {
	for _, a := range reviewAllowedRatings {
		if math.Abs(r-a) < 1e-6 {
			return true
		}
	}
	return false
}

type ReviewService struct {
	repo       *repository.ReviewPG
	chat       *repository.ChatPG
	cfg        config.Config
	httpClient *http.Client
	smsSender  *sms.Sender
}

func NewReviewService(repo *repository.ReviewPG, chat *repository.ChatPG, cfg config.Config) *ReviewService {
	return &ReviewService{
		repo:       repo,
		chat:       chat,
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 20 * time.Second},
		smsSender:  sms.NewSender(cfg.MTSBearer, cfg.NotisendAPIKey, cfg.NotisendProject),
	}
}

func (s *ReviewService) SendReview(ctx context.Context, authorID int32, reviewedUserID int32, rating float64, text *string) (map[string]any, error) {
	if reviewedUserID <= 0 {
		return nil, &AppError{400, "Id оцениваемого продавца должен быть положительным числом"}
	}
	if !isAllowedReviewRating(rating) {
		return nil, &AppError{400, "Рейтинг должен быть одним из: 1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5"}
	}
	if text != nil && utf8.RuneCountInString(strings.TrimSpace(*text)) > 2000 {
		return nil, &AppError{400, "Текст отзыва не должен превышать 2000 символов"}
	}
	ok, err := s.repo.UserExists(ctx, reviewedUserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AppError{400, "Продавец с таким id не найден"}
	}
	if authorID == reviewedUserID {
		return nil, &AppError{400, "Нельзя оставить отзыв самому себе"}
	}
	eligible, err := s.repo.HasDealOrReservation(ctx, authorID, reviewedUserID)
	if err != nil {
		return nil, err
	}
	if !eligible {
		return nil, &AppError{403, "Оставить отзыв можно только после покупки, резерва или общения в чате с продавцом"}
	}
	reviewID, err := s.repo.InsertReview(ctx, authorID, reviewedUserID, rating, text)
	if err != nil {
		if repository.IsPgUniqueViolation(err) {
			return nil, &AppError{400, "Вы уже оставили отзыв этому пользователю"}
		}
		return nil, err
	}

	s.notifyReviewStatusAsync(ctx, reviewID, "MODERATE")
	s.notifyReviewInChatAsync(ctx, reviewID)
	return map[string]any{"message": "Отзыв успешно оставлен и отправлен на модерацию"}, nil
}

func (s *ReviewService) UpdateReview(ctx context.Context, callerID int32, reviewID int32, rating float64, text *string, isAdmin bool) (map[string]any, error) {
	if reviewID <= 0 {
		return nil, &AppError{400, "Некорректный id отзыва"}
	}
	if !isAllowedReviewRating(rating) {
		return nil, &AppError{400, "Рейтинг должен быть одним из: 1, 1.5, 2, 2.5, 3, 3.5, 4, 4.5, 5"}
	}
	if text != nil && utf8.RuneCountInString(strings.TrimSpace(*text)) > 2000 {
		return nil, &AppError{400, "Текст отзыва не должен превышать 2000 символов"}
	}
	rev, err := s.repo.GetReviewByID(ctx, reviewID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{404, "Отзыв не найден"}
	}
	if err != nil {
		return nil, err
	}
	if !isAdmin {
		if rev.ReviewedByID != callerID {
			return nil, &AppError{403, "Вы можете редактировать только свой отзыв"}
		}
		if time.Since(rev.CreatedAt) > 30*24*time.Hour {
			return nil, &AppError{400, "Редактирование отзыва возможно только в течение 30 дней с момента создания"}
		}
		if err := s.repo.UpdateReview(ctx, reviewID, rating, text); err != nil {
			return nil, err
		}
		s.notifyReviewStatusAsync(ctx, reviewID, "MODERATE")
		return map[string]any{"message": "Отзыв успешно обновлен и отправлен на повторную модерацию"}, nil
	}

	// Редактирование администратором без ограничений по времени
	if err := s.repo.AdminUpdateReview(ctx, reviewID, rating, text); err != nil {
		return nil, err
	}
	// Уведомление на почту о действии администратора
	_, authorEmail, _, _, sellerEmail, _, _ := s.repo.GetReviewParties(ctx, reviewID)
	go func() {
		if strings.TrimSpace(s.cfg.SMTPHost) != "" {
			if sellerEmail != "" {
				_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, sellerEmail, "Отзыв отредактирован администратором", "<p>Администратор отредактировал отзыв по вашему профилю на TorguiSam.ru.</p>", s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
			}
			if callerID != rev.ReviewedByID && authorEmail != "" {
				_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, authorEmail, "Отзыв отредактирован администратором", "<p>Оставленный вами отзыв на TorguiSam.ru был отредактирован администратором.</p>", s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
			}
		}
	}()
	return map[string]any{"message": "Отзыв успешно отредактирован администратором"}, nil
}

func (s *ReviewService) DeleteReview(ctx context.Context, reviewID int32, callerID int32, isAdmin bool) (map[string]any, error) {
	if reviewID <= 0 {
		return nil, &AppError{400, "Некорректный id отзыва"}
	}
	rev, err := s.repo.GetReviewByID(ctx, reviewID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{404, "Отзыв не найден"}
	}
	if err != nil {
		return nil, err
	}
	if !isAdmin && rev.ReviewedByID != callerID {
		return nil, &AppError{403, "Вы можете удалять только свои отзывы"}
	}

	_, authorEmail, _, _, sellerEmail, _, _ := s.repo.GetReviewParties(ctx, reviewID)

	if err := s.repo.DeleteReview(ctx, reviewID); err != nil {
		return nil, err
	}

	// Уведомление пользователю на почту при удалении администратором
	if isAdmin {
		go func() {
			if strings.TrimSpace(s.cfg.SMTPHost) != "" {
				if sellerEmail != "" {
					_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, sellerEmail, "Отзыв удален администратором", "<p>Администратор удалил отзыв по вашему профилю на TorguiSam.ru.</p>", s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
				}
				if callerID != rev.ReviewedByID && authorEmail != "" {
					_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, authorEmail, "Отзыв удален администратором", "<p>Оставленный вами отзыв на TorguiSam.ru был удален администратором.</p>", s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
				}
			}
		}()
	}

	return map[string]any{"message": "Отзыв успешно удален"}, nil
}

func (s *ReviewService) AllReviews(ctx context.Context, userID *int32, page, limit int) (map[string]any, error) {
	if page < 1 {
		page = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset := (page - 1) * limit
	rows, total, err := s.repo.ListAllReviews(ctx, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	list := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		lt := r.CreatedAt.In(time.Local)
		list = append(list, map[string]any{
			"id":            r.ID,
			"rating":        r.Rating,
			"text":          valueOrEmpty(r.Text),
			"moderateState": r.ModerateState,
			"createdAt":     r.CreatedAt,
			"date":          fmt.Sprintf("%02d.%02d.%02d", lt.Day(), int(lt.Month()), lt.Year()%100),
			"reviewer": map[string]any{
				"id":          r.ReviewedByID,
				"fullName":    r.ReviewedByName,
				"phoneNumber": r.ReviewedByPhone,
			},
			"reviewedUser": map[string]any{
				"id":          r.ReviewedUserID,
				"fullName":    r.ReviewedName,
				"phoneNumber": r.ReviewedPhone,
			},
		})
	}
	return map[string]any{
		"reviews": list,
		"total":   total,
		"page":    page,
		"limit":   limit,
	}, nil
}

func (s *ReviewService) GetUserReviews(ctx context.Context, userID int32) (map[string]any, error) {
	rows, err := s.repo.ListApprovedForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	var sum float64
	for _, r := range rows {
		sum += r.Rating
	}
	var total float64
	if len(rows) > 0 {
		total = math.Round((sum/float64(len(rows)))*100) / 100
	}
	list := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		lt := r.CreatedAt.In(time.Local)
		list = append(list, map[string]any{
			"id":        r.ID,
			"rating":    r.Rating,
			"text":      valueOrEmpty(r.Text),
			"createdAt": r.CreatedAt,
			"date":      fmt.Sprintf("%02d.%02d.%02d", lt.Day(), int(lt.Month()), lt.Year()%100),
			"fullName":  r.FullName,
			"reviewer": map[string]any{
				"id":       r.AuthorID,
				"fullName": r.FullName,
				"photo":    r.Photo,
			},
		})
	}
	return map[string]any{
		"totalRating":  total,
		"reviewsCount": len(rows),
		"reviews":      list,
	}, nil
}

func (s *ReviewService) ModerateReview(ctx context.Context, reviewID int32, status string) (map[string]any, error) {
	st := strings.TrimSpace(strings.ToUpper(status))
	if st != "APPROVED" && st != "DENIDED" {
		return nil, &AppError{400, "Неверный статус модерации. Доступные статусы: APPROVED, DENIDED"}
	}
	if err := s.repo.SetReviewModeration(ctx, reviewID, st); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{404, "Отзыв для модерации не найден"}
		}
		return nil, err
	}
	s.notifyReviewStatusAsync(ctx, reviewID, st)
	s.notifyReviewStatusInChatAsync(ctx, reviewID, st)
	if st == "APPROVED" {
		return map[string]any{"message": "Отзыв успешно опубликован"}, nil
	}
	return map[string]any{"message": "Отзыв успешно отклонен"}, nil
}

func (s *ReviewService) AllReviewsToModerate(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.repo.ListModerateQueue(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"id":        r.ID,
			"rating":    r.Rating,
			"text":      r.Text,
			"createdAt": r.CreatedAt,
			"reviewedBy": map[string]any{
				"id":       r.ReviewedByID,
				"fullName": r.ReviewedByName,
			},
			"reviewedUser": map[string]any{
				"id":       r.ReviewedUserID,
				"fullName": r.ReviewedName,
			},
		})
	}
	return out, nil
}

func (s *ReviewService) StartAIModerationWorker(ctx context.Context) {
	if !s.cfg.AIModerationEnabled || strings.TrimSpace(s.cfg.YandexAPIKey) == "" || strings.TrimSpace(s.cfg.YandexFolderID) == "" {
		return
	}
	t := time.NewTicker(30 * time.Second)
	go func() {
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = s.runReviewAIPoll(ctx)
			}
		}
	}()
}

func (s *ReviewService) runReviewAIPoll(ctx context.Context) error {
	items, err := s.repo.ListPendingAIModeration(ctx, 20)
	if err != nil {
		return err
	}
	for _, it := range items {
		decision, _, err := s.aiReviewDecision(ctx, it.Text)
		if err != nil {
			continue
		}
		switch decision {
		case "APPROVED":
			_ = s.repo.SetReviewModeration(ctx, it.ID, "APPROVED")
			s.notifyReviewStatusAsync(ctx, it.ID, "APPROVED")
			s.notifyReviewStatusInChatAsync(ctx, it.ID, "APPROVED")
		case "DENIED":
			_ = s.repo.SetReviewModeration(ctx, it.ID, "DENIDED")
			s.notifyReviewStatusAsync(ctx, it.ID, "DENIDED")
			s.notifyReviewStatusInChatAsync(ctx, it.ID, "DENIDED")
		default:
			// Остается в ручной очереди MODERATE (уже помечен aiCheckedAt = NOW(), повторно в ИИ не пойдёт).
		}
	}
	return nil
}

func (s *ReviewService) aiReviewDecision(ctx context.Context, text *string) (string, string, error) {
	model := strings.TrimSpace(s.cfg.AITextModel)
	if model == "" {
		model = "qwen3.6-35b-a3b"
	}

	var rawText string
	var err error
	if isLegacyYandexGPTModel(model) {
		rawText, err = s.aiReviewDecisionLegacy(ctx, model, text)
	} else {
		rawText, err = s.aiReviewDecisionOpenAICompat(ctx, model, text)
	}
	if err != nil {
		return "", "", err
	}

	clean := cleanupModelJSON(rawText)
	var parsed struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(clean), &parsed); err != nil {
		return "", "", err
	}
	d := strings.ToUpper(strings.TrimSpace(parsed.Decision))
	if d != "APPROVED" && d != "DENIED" && d != "MANUAL" {
		return "", "", errors.New("invalid decision")
	}
	return d, parsed.Reason, nil
}

func (s *ReviewService) aiReviewDecisionLegacy(ctx context.Context, model string, text *string) (string, error) {
	payload := map[string]any{
		"modelUri": textModelURI(s.cfg.YandexFolderID, model),
		"completionOptions": map[string]any{
			"stream":      false,
			"temperature": 0.05,
			"maxTokens":   200,
		},
		"messages": []map[string]string{
			{"role": "system", "text": reviewAIPrompt},
			{"role": "user", "text": "Отзыв: " + valueOrEmpty(text)},
		},
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, yandexTextEndpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Api-Key "+s.cfg.YandexAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("ai status %d", resp.StatusCode)
	}
	var r struct {
		Result struct {
			Alternatives []struct {
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
			} `json:"alternatives"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", err
	}
	if len(r.Result.Alternatives) == 0 {
		return "", errors.New("no alternatives")
	}
	return r.Result.Alternatives[0].Message.Text, nil
}

func (s *ReviewService) aiReviewDecisionOpenAICompat(ctx context.Context, model string, text *string) (string, error) {
	modelURI := model
	if !strings.HasPrefix(modelURI, "gpt://") {
		modelURI = fmt.Sprintf("gpt://%s/%s", s.cfg.YandexFolderID, model)
	}
	efforts := []string{"none", "low", ""}
	var lastErr error
	for idx, effort := range efforts {
		payload := map[string]any{
			"model":       modelURI,
			"max_tokens":  512,
			"temperature": 0.05,
			"messages": []map[string]any{
				{"role": "system", "content": reviewAIPrompt},
				{"role": "user", "content": "Отзыв: " + valueOrEmpty(text)},
			},
		}
		if effort != "" {
			payload["reasoning_effort"] = effort
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, yandexVisionEndpoint, bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Api-Key "+s.cfg.YandexAPIKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-folder-id", s.cfg.YandexFolderID)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return "", err
		}
		rawBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusBadRequest && idx < len(efforts)-1 {
			lowBody := strings.ToLower(string(rawBody))
			if strings.Contains(lowBody, "reasoning") || strings.Contains(lowBody, "effort") {
				lastErr = fmt.Errorf("ai status 400 (effort=%s)", effort)
				continue
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("ai status %d", resp.StatusCode)
		}
		var r struct {
			Choices []struct {
				Message struct {
					Content          *string `json:"content"`
					ReasoningContent *string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(rawBody, &r); err != nil {
			return "", err
		}
		if len(r.Choices) == 0 {
			return "", errors.New("no choices")
		}
		if r.Choices[0].Message.Content != nil && strings.TrimSpace(*r.Choices[0].Message.Content) != "" {
			return *r.Choices[0].Message.Content, nil
		}
		if r.Choices[0].Message.ReasoningContent != nil && strings.TrimSpace(*r.Choices[0].Message.ReasoningContent) != "" {
			return *r.Choices[0].Message.ReasoningContent, nil
		}
		return "", errors.New("empty response")
	}
	return "", lastErr
}

func (s *ReviewService) notifyReviewStatusAsync(ctx context.Context, reviewID int32, status string) {
	authorName, authorEmail, _, sellerName, sellerEmail, _, err := s.repo.GetReviewParties(ctx, reviewID)
	if err != nil {
		return
	}
	subjectAuthor := "Статус вашего отзыва"
	subjectSeller := "Новый/обновленный отзыв"
	bodyAuthor := fmt.Sprintf("<p>Здравствуйте, %s.</p><p>Статус отзыва: <b>%s</b>.</p>", authorName, status)
	bodySeller := fmt.Sprintf("<p>По вашему профилю обновился статус отзыва: <b>%s</b>.</p>", status)
	if status == "MODERATE" {
		subjectAuthor = "Ваш отзыв отправлен на модерацию"
		bodyAuthor = fmt.Sprintf("<p>Здравствуйте, %s.</p><p>Ваш отзыв принят и отправлен на модерацию.</p>", authorName)
		subjectSeller = "Новый отзыв ожидает модерацию"
		bodySeller = fmt.Sprintf("<p>Здравствуйте, %s.</p><p>По вашему профилю оставили новый отзыв. После модерации он появится публично.</p>", sellerName)
	}
	go func() {
		if strings.TrimSpace(s.cfg.SMTPHost) != "" {
			_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, authorEmail, subjectAuthor, bodyAuthor, s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
			_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, sellerEmail, subjectSeller, bodySeller, s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
		}
	}()
}

func (s *ReviewService) notifyReviewInChatAsync(ctx context.Context, reviewID int32) {
	if s.chat == nil {
		return
	}
	meta, err := s.repo.GetReviewMeta(ctx, reviewID)
	if err != nil {
		return
	}
	go func() {
		chat, err := s.chat.FindDirectChatBetweenUsers(context.Background(), meta.ReviewedByID, meta.ReviewedUserID)
		if err != nil {
			log.Printf("review chat find failed review=%d: %v", reviewID, err)
			return
		}
		var chatID int32
		if chat == nil {
			chatID, err = s.chat.InsertDirectChat(context.Background(), meta.ReviewedByID, meta.ReviewedUserID)
			if err != nil {
				log.Printf("review chat create failed review=%d: %v", reviewID, err)
				return
			}
		} else {
			chatID = chat.ID
		}
		content := fmt.Sprintf("Оставлен новый отзыв (%0.1f★) пользователю \"%s\". Отзыв отправлен на модерацию.", meta.Rating, meta.ReviewedName)
		if _, _, _, _, _, err := s.chat.InsertChatMessage(context.Background(), chatID, meta.ReviewedByID, content); err != nil {
			log.Printf("review chat notify failed review=%d chat=%d: %v", reviewID, chatID, err)
		}
	}()
}

func (s *ReviewService) notifyReviewStatusInChatAsync(ctx context.Context, reviewID int32, status string) {
	if s.chat == nil {
		return
	}
	meta, err := s.repo.GetReviewMeta(ctx, reviewID)
	if err != nil {
		return
	}
	go func() {
		chat, err := s.chat.FindDirectChatBetweenUsers(context.Background(), meta.ReviewedByID, meta.ReviewedUserID)
		if err != nil || chat == nil {
			return
		}
		content := fmt.Sprintf("Статус отзыва (%0.1f★) обновлен: %s.", meta.Rating, status)
		if _, _, _, _, _, err := s.chat.InsertChatMessage(context.Background(), chat.ID, meta.ReviewedUserID, content); err != nil {
			log.Printf("review chat status failed review=%d chat=%d: %v", reviewID, chat.ID, err)
		}
	}()
}

func valueOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s *ReviewService) CreateAppeal(ctx context.Context, userID, reviewID int32, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return &AppError{400, "Причина апелляции обязательна"}
	}
	if err := s.repo.CreateReviewAppeal(ctx, reviewID, userID, reason); err != nil {
		return err
	}
	s.notifyAppealInChatAsync(ctx, userID, reviewID, reason)
	return nil
}

func (s *ReviewService) MyAppeals(ctx context.Context, userID int32) ([]repository.ReviewAppealRow, error) {
	uid := userID
	return s.repo.ListReviewAppeals(ctx, &uid)
}

func (s *ReviewService) AllAppeals(ctx context.Context) ([]repository.ReviewAppealRow, error) {
	return s.repo.ListReviewAppeals(ctx, nil)
}

func (s *ReviewService) ResolveAppeal(ctx context.Context, moderatorID int32, appealID int64, status string, note *string) error {
	st := strings.ToUpper(strings.TrimSpace(status))
	if st != "APPROVED" && st != "REJECTED" {
		return &AppError{400, "status должен быть APPROVED или REJECTED"}
	}
	return s.repo.ResolveReviewAppeal(ctx, appealID, moderatorID, st, note)
}

func (s *ReviewService) notifyAppealInChatAsync(ctx context.Context, userID, reviewID int32, reason string) {
	if s.chat == nil {
		return
	}
	meta, err := s.repo.GetReviewMeta(ctx, reviewID)
	if err != nil {
		return
	}
	go func() {
		chat, err := s.chat.FindDirectChatBetweenUsers(context.Background(), meta.ReviewedByID, meta.ReviewedUserID)
		if err != nil || chat == nil {
			return
		}
		senderID := meta.ReviewedByID
		if userID == meta.ReviewedUserID {
			senderID = meta.ReviewedUserID
		}
		content := "Подана апелляция по отзыву. Причина: " + strings.TrimSpace(reason)
		if _, _, _, _, _, err := s.chat.InsertChatMessage(context.Background(), chat.ID, senderID, content); err != nil {
			log.Printf("review appeal chat failed review=%d chat=%d: %v", reviewID, chat.ID, err)
		}
	}()
}

func (s *ReviewService) sendSMS(phone, message string) {
	if s.smsSender != nil {
		s.smsSender.SendAsync(phone, message)
		return
	}
	phone = strings.TrimSpace(phone)
	message = strings.TrimSpace(message)
	if phone == "" || message == "" {
		return
	}
	if strings.TrimSpace(s.cfg.MTSBearer) != "" {
		body := map[string]any{
			"submits": []any{map[string]any{"msid": phone, "message": message}},
			"naming":  "Torguisamru",
		}
		if err := s.httpPostJSON(context.Background(), "https://api.mts.ru/client-omni-adapter_production/1.0.2/mcom/messageManagement/messages", body, s.cfg.MTSBearer); err != nil {
			log.Printf("review notify sms(mts) failed: phone=%s err=%v", phone, err)
		}
		return
	}
	if strings.TrimSpace(s.cfg.NotisendAPIKey) != "" {
		u := "https://sms.notisend.ru/api/message/send?project=" + url.QueryEscape(s.cfg.NotisendProject) +
			"&message=" + url.QueryEscape(message) +
			"&recipients=" + url.QueryEscape(phone) +
			"&apikey=" + url.QueryEscape(s.cfg.NotisendAPIKey)
		resp, err := http.Get(u)
		if err != nil {
			log.Printf("review notify sms(notisend) failed: phone=%s err=%v", phone, err)
			return
		}
		_ = resp.Body.Close()
	}
}

func (s *ReviewService) httpPostJSON(ctx context.Context, endpoint string, body any, bearer string) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(bearer) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(bearer))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return errors.New("sms gateway status " + resp.Status)
	}
	return nil
}
