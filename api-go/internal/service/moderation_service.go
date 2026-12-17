package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"med-vito/api-go/internal/config"
	"med-vito/api-go/internal/domain"
	"med-vito/api-go/internal/repository"
)

const (
	aiApprovedReason             = "Одобрено ИИ автоматически"
	visionTechnicalErrorReason   = "Ошибка анализа фото, требуется ручная проверка"
	textTechnicalErrorReason     = "Ошибка ИИ-сервиса, требуется ручная проверка"
	defaultManualReviewReason    = "Требуется ручная проверка"
	yandexTextEndpoint           = "https://llm.api.cloud.yandex.net/foundationModels/v1/completion"
	yandexVisionEndpoint         = "https://ai.api.cloud.yandex.net/v1/chat/completions"
	visionImageDownloadTimeout   = 30 * time.Second
	visionRequestTimeout         = 60 * time.Second
	textRequestTimeout           = 25 * time.Second
	visionModerationUserAgent    = "MedVito-ModerationWorker/1.0"
	moderationWorkerDefaultDelay = 30 * time.Second
)

const textSystemPrompt = `Ты — автоматический модератор объявлений на маркетплейсе.


Запрещено:
- Контакты в тексте: телефон, email, ник в мессенджере (даже написанные словами: "восемь девятьсот", "собака", "тг @...")
- Внешние ссылки (http://, t.me/, wa.me/ и т.д.)
- Нецензурная лексика и оскорбления
- Мошеннические признаки: "предоплата", "переведи деньги", "только безнал", "аванс"
- SEO-спам: многократные повторы одних и тех же слов или ключевых фраз, бессмысленный набор текста, перечисление несвязанных слов для выдачи в поиске
- НЕ является спамом: вежливые фразы продавца ("советуем заглянуть", "в нашем профиле есть другие товары", "отличное качество"), стандартные описания товара, упоминание ассортимента магазина


ВАЖНО — цена НЕ является критерием модерации:
- Никогда не помечай объявление как SUSPICIOUS или VIOLATION только из-за цены (низкой, высокой, нулевой).
- Цена 1 рубль, 100 рублей или 1 000 000 рублей — не нарушение.
- fraud = VIOLATION допустим ТОЛЬКО при наличии явных мошеннических фраз (предоплата, аванс, переводи деньги и т.д.), но НЕ из-за цены.


Для каждого из 4 критериев укажи статус: OK / SUSPICIOUS / VIOLATION.
- OK — нарушений нет
- SUSPICIOUS — есть признаки, но неоднозначно (требуется модератор)
- VIOLATION — явное нарушение (автоотказ)

Итоговое решение:
- APPROVED — все критерии OK
- MANUAL — хотя бы один SUSPICIOUS, нет VIOLATION
- DENIED — хотя бы один VIOLATION

Отвечай СТРОГО в JSON без markdown-обёртки:
{
  "category": "APPROVED" | "MANUAL" | "DENIED",
  "reason": "Объяснение на русском (пустая строка если APPROVED)",
  "details": {
    "categorization": "OK" | "SUSPICIOUS" | "VIOLATION",
    "spam": "OK" | "SUSPICIOUS" | "VIOLATION",
    "fraud": "OK" | "SUSPICIOUS" | "VIOLATION",
    "contacts": "OK" | "SUSPICIOUS" | "VIOLATION"
  }
}`

const visionPrompt = `Это фото для объявления на маркетплейсе.

Проверь наличие ЛЮБОГО из следующих явных нарушений:
1. Оружие, боеприпасы, взрывчатка, ножи как основной товар
2. NSFW / откровенный контент / части тела
3. Насилие, кровь, шокирующие материалы
4. Скриншот стороннего сайта/приложения с контактами (телефон, email, ник)
5. Наркотики, алкоголь, табак

Правила принятия решения:
- DENIED — только если одно из нарушений выше явно присутствует на фото.
- MANUAL — только если нарушение неоднозначно или фото полностью нечитаемо (чёрный экран, повреждённый файл). Немного нечёткое, тёмное или снятое под углом фото обычного товара — это APPROVED, не MANUAL.
- APPROVED — фото обычного товара без нарушений из списка выше, в том числе нечёткое, тёмное, снятое с необычного угла.

Ответь СТРОГО в JSON без markdown-обёртки:
{
  "decision": "APPROVED" | "MANUAL" | "DENIED",
  "reason": "Объяснение на русском что именно нарушено (пустая строка если APPROVED)"
}

DENIED — явное нарушение из списка выше
MANUAL — сомнительно, нужна ручная проверка
APPROVED — фото подходит`

type TextModerationResult struct {
	Category string `json:"category"`
	Reason   string `json:"reason"`
	Details  struct {
		Categorization string `json:"categorization"`
		Spam           string `json:"spam"`
		Fraud          string `json:"fraud"`
		Contacts       string `json:"contacts"`
	} `json:"details"`
}

type VisionModerationResult struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type ModerationService struct {
	cfg          config.Config
	repo         *repository.ProductPG
	support      *SupportService
	httpClient   *http.Client
	pollInterval time.Duration
	batchSize    int

	mu           sync.Mutex
	isProcessing bool
}

func NewModerationService(cfg config.Config, repo *repository.ProductPG, support *SupportService) *ModerationService {
	poll := time.Duration(cfg.AIModerationPollInterval) * time.Second
	if poll <= 0 {
		poll = moderationWorkerDefaultDelay
	}
	batchSize := cfg.AIModerationBatchSize
	if batchSize <= 0 {
		batchSize = 5
	}
	return &ModerationService{
		cfg:          cfg,
		repo:         repo,
		support:      support,
		httpClient:   &http.Client{},
		pollInterval: poll,
		batchSize:    batchSize,
	}
}

func (s *ModerationService) Enabled() bool {
	return s.cfg.AIModerationEnabled &&
		strings.TrimSpace(s.cfg.YandexFolderID) != "" &&
		strings.TrimSpace(s.cfg.YandexAPIKey) != ""
}

func (s *ModerationService) Start(ctx context.Context) {
	if !s.Enabled() {
		log.Printf("AI moderation worker disabled (AI_MODERATION_ENABLED is false or Yandex credentials missing)")
		return
	}
	log.Printf("AI moderation worker started. Poll interval: %ds, Text model: %s, Vision enabled: %t (model: %s)",
		int(math.Round(s.pollInterval.Seconds())), s.cfg.AITextModel, s.cfg.AIVisionEnabled, s.cfg.AIVisionModel)
	go s.run(ctx)
}

func (s *ModerationService) run(ctx context.Context) {
	s.runPoll(ctx)
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Printf("AI moderation worker stopped")
			return
		case <-ticker.C:
			s.runPoll(ctx)
		}
	}
}

func (s *ModerationService) runPoll(ctx context.Context) {
	s.mu.Lock()
	if s.isProcessing {
		s.mu.Unlock()
		log.Printf("AI moderation worker: previous poll still running, skipping tick")
		return
	}
	s.isProcessing = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.isProcessing = false
		s.mu.Unlock()
	}()

	products, err := s.repo.ListPendingAIModeration(ctx, s.batchSize)
	if err != nil {
		log.Printf("AI moderation worker poll error: %v", err)
		return
	}
	if len(products) == 0 {
		return
	}

	log.Printf("AI moderation worker: found %d product(s) pending moderation", len(products))
	for _, product := range products {
		s.processProduct(ctx, product)
	}
}

func (s *ModerationService) processProduct(ctx context.Context, product repository.AIModerationProduct) {
	log.Printf(`AI moderation worker: [#%d] Processing "%s"`, product.ID, product.Name)

	textResult, err := s.moderateText(ctx, product.Name, product.Description, product.CategoryName, product.SubCategoryName, product.Price)
	if err != nil {
		log.Printf("AI moderation worker: [#%d] text moderation error: %v", product.ID, err)
		return
	}
	log.Printf("AI moderation worker: [#%d] Text -> %s%s", product.ID, textResult.Category, formatReasonSuffix(textResult.Reason))

	if textResult.Category == "DENIED" {
		if err := s.applyDecision(ctx, product.ID, "DENIDED", nullableReason(textResult.Reason)); err != nil {
			log.Printf("AI moderation worker: [#%d] apply denied decision error: %v", product.ID, err)
		}
		return
	}

	visionDecision := "APPROVED"
	visionReason := ""
	visionTechnicalFailure := false

	if !s.cfg.AIVisionEnabled {
		log.Printf("AI moderation worker: [#%d] Vision moderation disabled (AI_VISION_MODERATION_ENABLED=false)", product.ID)
	} else if len(product.Images) == 0 {
		log.Printf("AI moderation worker: [#%d] Vision moderation skipped (product has 0 images)", product.ID)
	} else {
		log.Printf("AI moderation worker: [#%d] Vision moderation checking %d image(s)...", product.ID, len(product.Images))
		for idx, imageURL := range product.Images {
			visionResult, err := s.moderateImage(ctx, imageURL)
			if err != nil {
				log.Printf("AI moderation worker: [#%d] Vision [%d/%d] error: %v", product.ID, idx+1, len(product.Images), err)
				visionTechnicalFailure = true
				continue
			}
			log.Printf("AI moderation worker: [#%d] Vision [%d/%d] -> %s%s", product.ID, idx+1, len(product.Images), visionResult.Decision, formatReasonSuffix(visionResult.Reason))

			if visionResult.Decision == "MANUAL" && visionResult.Reason == visionTechnicalErrorReason {
				visionTechnicalFailure = true
				continue
			}
			if visionResult.Decision == "DENIED" {
				visionDecision = "DENIED"
				visionReason = visionResult.Reason
				break
			}
			if visionResult.Decision == "MANUAL" {
				visionDecision = "MANUAL"
				visionReason = visionResult.Reason
			}
		}
	}

	if visionDecision == "DENIED" {
		if err := s.applyDecision(ctx, product.ID, "DENIDED", nullableReason(visionReason)); err != nil {
			log.Printf("AI moderation worker: [#%d] apply denied vision decision error: %v", product.ID, err)
		}
		return
	}

	var reasons []string
	if textResult.Category == "MANUAL" && strings.TrimSpace(textResult.Reason) != "" {
		reasons = append(reasons, "Текст: "+strings.TrimSpace(textResult.Reason))
	}
	if visionDecision == "MANUAL" && strings.TrimSpace(visionReason) != "" {
		reasons = append(reasons, "Фото: "+strings.TrimSpace(visionReason))
	}
	// Техническая ошибка анализа фото блокирует автоодобрение только в строгом режиме
	if visionTechnicalFailure && visionDecision != "MANUAL" && s.cfg.AIVisionStrict {
		reasons = append(reasons, visionTechnicalErrorReason)
	}

	if len(reasons) > 0 {
		manualReason := strings.Join(reasons, " / ")
		if err := s.applyDecision(ctx, product.ID, "AI_REVIEWED", &manualReason); err != nil {
			log.Printf("AI moderation worker: [#%d] apply manual decision error: %v", product.ID, err)
			return
		}
		log.Printf("AI moderation worker: [#%d] -> MANUAL (%s)", product.ID, manualReason)
		return
	}

	if textResult.Category == "APPROVED" && visionDecision == "APPROVED" {
		if err := s.applyDecision(ctx, product.ID, "APPROVED", stringPtr(aiApprovedReason)); err != nil {
			log.Printf("AI moderation worker: [#%d] apply approved decision error: %v", product.ID, err)
			return
		}
		log.Printf("AI moderation worker: [#%d] -> APPROVED (%s)", product.ID, aiApprovedReason)
		return
	}

	if err := s.applyDecision(ctx, product.ID, "AI_REVIEWED", stringPtr(defaultManualReviewReason)); err != nil {
		log.Printf("AI moderation worker: [#%d] apply fallback manual decision error: %v", product.ID, err)
		return
	}
	log.Printf("AI moderation worker: [#%d] -> MANUAL (fallback)", product.ID)
}

func (s *ModerationService) applyDecision(ctx context.Context, productID int32, state string, reason *string) error {
	if err := s.repo.SetModerationState(ctx, productID, state, reason); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"state": state, "reason": reason})
	actorRole := "AI"
	s.repo.InsertModerationAudit(ctx, nil, &actorRole, "product", int64(productID), "AI_MODERATION_DECISION", payload)

	if state == "DENIDED" && reason != nil && s.support != nil {
		name, sellerID, err := s.repo.GetProductNameAndSeller(ctx, productID)
		if err == nil {
			msg := fmt.Sprintf("❌ Ваш товар «%s» был отклонён автоматической модерацией.\n\nПричина: %s\n\nЕсли вы считаете, что произошла ошибка, обратитесь в Службу поддержки.", name, *reason)
			go s.support.NotifyUserBilling(context.Background(), sellerID, msg)
		}
	} else if state == "APPROVED" && s.support != nil {
		name, sellerID, err := s.repo.GetProductNameAndSeller(ctx, productID)
		if err == nil {
			msg := fmt.Sprintf("✅ Ваш товар «%s» успешно прошёл автоматическую модерацию и опубликован.", name)
			go s.support.NotifyUserBilling(context.Background(), sellerID, msg)
		}
	} else if state == "AI_REVIEWED" && s.support != nil {
		name, sellerID, err := s.repo.GetProductNameAndSeller(ctx, productID)
		if err == nil {
			msg := fmt.Sprintf("🔍 Ваш товар «%s» передан на ручную проверку модератором. Мы уведомим вас о результате.", name)
			go s.support.NotifyUserBilling(context.Background(), sellerID, msg)
		}
	}
	return nil
}

func (s *ModerationService) moderateText(ctx context.Context, name string, description *string, categoryName, subcategoryName string, price int32) (*TextModerationResult, error) {
	userPrompt := fmt.Sprintf("Категория: %s\nПодкатегория: %s\nЦена: %d руб.\nНазвание: %s\nОписание: %s",
		categoryName,
		subcategoryName,
		price,
		name,
		descriptionOrDefault(description, "не указано"),
	)
	userPrompt += "\n\nВажно: низкая цена сама по себе не является нарушением. Нельзя отклонять объявление только из-за цены без явных дополнительных признаков мошенничества, контактов, ссылок, предоплаты или спама."

	var rawText string
	var err error
	if isLegacyYandexGPTModel(s.cfg.AITextModel) {
		rawText, err = s.callYandexFoundationText(ctx, userPrompt)
	} else {
		rawText, err = s.callOpenAICompatText(ctx, userPrompt)
	}
	if err != nil {
		log.Printf("AI moderation worker: text moderation request error: %v", err)
		return fallbackTextResult(), nil
	}
	if strings.TrimSpace(rawText) == "" {
		return fallbackTextResult(), nil
	}

	cleaned := cleanupModelJSON(rawText)
	var parsed TextModerationResult
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		log.Printf("AI moderation worker: text moderation parse error: %v input=%s", err, cleaned)
		return fallbackTextResult(), nil
	}
	if !validTextCategory(parsed.Category) || strings.TrimSpace(parsed.Reason) == "" && parsed.Category != "APPROVED" {
		log.Printf("AI moderation worker: text moderation invalid payload: %s", cleaned)
		return fallbackTextResult(), nil
	}
	parsed = normalizePriceOnlyModerationDecision(parsed)
	return &parsed, nil
}

func isLegacyYandexGPTModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(m, "yandexgpt")
}

func (s *ModerationService) callYandexFoundationText(ctx context.Context, userPrompt string) (string, error) {
	payload := map[string]any{
		"modelUri": textModelURI(s.cfg.YandexFolderID, s.cfg.AITextModel),
		"completionOptions": map[string]any{
			"stream":      false,
			"temperature": 0.05,
			"maxTokens":   250,
		},
		"messages": []map[string]string{
			{"role": "system", "text": textSystemPrompt},
			{"role": "user", "text": userPrompt},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, yandexTextEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Api-Key "+s.cfg.YandexAPIKey)
	req.Header.Set("Content-Type", "application/json")

	client := *s.httpClient
	client.Timeout = textRequestTimeout
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("transport error: %w", err)
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("bad status %d body=%s", resp.StatusCode, string(rawBody))
	}

	var response struct {
		Result struct {
			Alternatives []struct {
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
			} `json:"alternatives"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rawBody, &response); err != nil {
		return "", fmt.Errorf("decode error: %w", err)
	}
	if len(response.Result.Alternatives) == 0 {
		return "", errors.New("response missing alternatives")
	}
	return response.Result.Alternatives[0].Message.Text, nil
}

func (s *ModerationService) callOpenAICompatText(ctx context.Context, userPrompt string) (string, error) {
	model := strings.TrimSpace(s.cfg.AITextModel)
	if model == "" {
		model = "qwen3.6-35b-a3b"
	}
	modelURI := model
	if !strings.HasPrefix(modelURI, "gpt://") {
		modelURI = fmt.Sprintf("gpt://%s/%s", s.cfg.YandexFolderID, model)
	}

	payload := map[string]any{
		"model":       modelURI,
		"max_tokens":  1200,
		"temperature": 0.05,
		"messages": []map[string]any{
			{"role": "system", "content": textSystemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, yandexVisionEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Api-Key "+s.cfg.YandexAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-folder-id", s.cfg.YandexFolderID)

	client := *s.httpClient
	client.Timeout = visionRequestTimeout
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("transport error: %w", err)
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("bad status %d body=%s", resp.StatusCode, string(rawBody))
	}

	var response struct {
		Choices []struct {
			Message struct {
				Content          *string `json:"content"`
				ReasoningContent *string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rawBody, &response); err != nil {
		return "", fmt.Errorf("decode error: %w, rawBody=%s", err, string(rawBody))
	}
	if len(response.Choices) == 0 {
		return "", fmt.Errorf("response missing choices: %s", string(rawBody))
	}
	if response.Choices[0].Message.Content != nil && strings.TrimSpace(*response.Choices[0].Message.Content) != "" {
		return *response.Choices[0].Message.Content, nil
	}
	if response.Choices[0].Message.ReasoningContent != nil && strings.TrimSpace(*response.Choices[0].Message.ReasoningContent) != "" {
		log.Printf("AI moderation worker: [Text] Content is empty, falling back to ReasoningContent")
		return *response.Choices[0].Message.ReasoningContent, nil
	}
	return "", fmt.Errorf("response missing content and reasoning_content: %s", string(rawBody))
}

// textModelURI собирает modelUri для legacy YandexGPT моделей.
func textModelURI(folderID, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		model = "yandexgpt-lite/latest"
	}
	if strings.HasPrefix(model, "gpt://") {
		return model
	}
	if !strings.Contains(model, "/") {
		model += "/latest"
	}
	return fmt.Sprintf("gpt://%s/%s", folderID, model)
}

func normalizePriceOnlyModerationDecision(in TextModerationResult) TextModerationResult {
	if !isPriceOnlyModerationDecision(in) {
		return in
	}

	in.Category = "APPROVED"
	in.Reason = ""
	in.Details.Categorization = "OK"
	in.Details.Spam = "OK"
	in.Details.Fraud = "OK"
	in.Details.Contacts = "OK"
	return in
}

func isPriceOnlyModerationDecision(in TextModerationResult) bool {
	if strings.EqualFold(strings.TrimSpace(in.Category), "APPROVED") {
		return false
	}

	reason := strings.ToLower(strings.TrimSpace(in.Reason))
	if reason == "" {
		return false
	}

	priceMarkers := []string{"низк", "дешев", "занижен", "цена", "стоим", "рын", "price", "cheap", "1 руб", "подозр"}
	hasPriceMarker := false
	for _, marker := range priceMarkers {
		if strings.Contains(reason, marker) {
			hasPriceMarker = true
			break
		}
	}
	if !hasPriceMarker {
		return false
	}

	// Явные мошеннические признаки — не перехватываем, пусть остаётся DENIED/MANUAL.
	explicitViolationMarkers := []string{
		"предоплат", "аванс", "перевод", "безнал", "обман", "мошенн",
		"telegram", "whatsapp", "телефон", "email", "почт", "ссылка",
		"http", "t.me", "wa.me", "@", "контакт", "мат", "оскорб", "спам",
	}
	for _, marker := range explicitViolationMarkers {
		if strings.Contains(reason, marker) {
			return false
		}
	}

	// Contacts или Spam VIOLATION — реальное нарушение, не трогаем.
	if strings.EqualFold(strings.TrimSpace(in.Details.Contacts), "VIOLATION") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(in.Details.Spam), "VIOLATION") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(in.Details.Categorization), "VIOLATION") {
		return false
	}
	// fraud VIOLATION допустимо перехватывать, если reason содержит только ценовые слова
	// (ИИ ошибочно интерпретирует низкую цену как мошенничество).
	// Contacts и Spam уже проверены выше — они OK, значит перехватываем.

	return true
}

func (s *ModerationService) moderateImage(ctx context.Context, imageURL string) (*VisionModerationResult, error) {
	base64Image, mimeType, err := s.downloadImageAsBase64(ctx, imageURL)
	if err != nil {
		log.Printf("AI moderation worker: [Vision] download error for %s: %v", imageURL, err)
		return fallbackVisionResult(), nil
	}

	visionModel := strings.TrimSpace(s.cfg.AIVisionModel)
	if visionModel == "" {
		visionModel = "qwen3.6-35b-a3b"
	}
	modelURI := visionModel
	if !strings.HasPrefix(modelURI, "gpt://") {
		modelURI = fmt.Sprintf("gpt://%s/%s", s.cfg.YandexFolderID, visionModel)
	}

	payload := map[string]any{
		"model":       modelURI,
		"max_tokens":  1500,
		"temperature": 0.05,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "image_url",
						"image_url": map[string]string{
							"url": fmt.Sprintf("data:%s;base64,%s", mimeType, base64Image),
						},
					},
					{
						"type": "text",
						"text": visionPrompt,
					},
				},
			},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, yandexVisionEndpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Api-Key "+s.cfg.YandexAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-folder-id", s.cfg.YandexFolderID)

	client := *s.httpClient
	client.Timeout = visionRequestTimeout
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("AI moderation worker: [Vision] transport error: %v", err)
		return fallbackVisionResult(), nil
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("AI moderation worker: [Vision] bad status %d body=%s", resp.StatusCode, string(rawBody))
		return fallbackVisionResult(), nil
	}

	var response struct {
		Choices []struct {
			Message struct {
				Content          *string `json:"content"`
				ReasoningContent *string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(rawBody, &response); err != nil {
		log.Printf("AI moderation worker: [Vision] decode error: %v, rawBody=%s", err, string(rawBody))
		return fallbackVisionResult(), nil
	}
	if len(response.Choices) == 0 {
		log.Printf("AI moderation worker: [Vision] response missing choices: %s", string(rawBody))
		return fallbackVisionResult(), nil
	}

	var rawText string
	if response.Choices[0].Message.Content != nil && strings.TrimSpace(*response.Choices[0].Message.Content) != "" {
		rawText = *response.Choices[0].Message.Content
	} else if response.Choices[0].Message.ReasoningContent != nil && strings.TrimSpace(*response.Choices[0].Message.ReasoningContent) != "" {
		log.Printf("AI moderation worker: [Vision] Content is empty, falling back to ReasoningContent")
		rawText = *response.Choices[0].Message.ReasoningContent
	} else {
		log.Printf("AI moderation worker: [Vision] response missing content and reasoning_content: %s", string(rawBody))
		return fallbackVisionResult(), nil
	}

	cleaned := cleanupModelJSON(rawText)
	var parsed VisionModerationResult
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		log.Printf("AI moderation worker: [Vision] parse error: %v input=%s", err, cleaned)
		return fallbackVisionResult(), nil
	}
	if !validVisionDecision(parsed.Decision) {
		log.Printf("AI moderation worker: [Vision] invalid payload: %s", cleaned)
		return fallbackVisionResult(), nil
	}
	return &parsed, nil
}

func (s *ModerationService) downloadImageAsBase64(ctx context.Context, imageURL string) (string, string, error) {
	trimmed := strings.TrimSpace(imageURL)
	if trimmed == "" {
		return "", "", errors.New("empty image url")
	}

	var rawBytes []byte

	// 1. Data URI: data:image/png;base64,....
	if strings.HasPrefix(trimmed, "data:") {
		parts := strings.SplitN(trimmed, ",", 2)
		if len(parts) != 2 {
			return "", "", errors.New("invalid data URI")
		}
		data, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			return "", "", fmt.Errorf("base64 decode error: %w", err)
		}
		rawBytes = data
	} else {
		// 2. Относительный или полный URL
		targetURL := trimmed
		if strings.HasPrefix(trimmed, "/") {
			baseURL := strings.TrimRight(s.cfg.BaseURL, "/")
			if baseURL == "" {
				baseURL = "http://localhost:3000"
			}
			targetURL = baseURL + trimmed
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "", "", err
		}
		req.Header.Set("User-Agent", visionModerationUserAgent)

		client := *s.httpClient
		client.Timeout = visionImageDownloadTimeout
		resp, err := client.Do(req)
		if err != nil {
			return "", "", err
		}
		defer resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			rawBody, _ := io.ReadAll(resp.Body)
			return "", "", fmt.Errorf("download status %d body=%s", resp.StatusCode, string(rawBody))
		}

		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", "", err
		}
		rawBytes = data
	}

	if len(rawBytes) == 0 {
		return "", "", errors.New("empty image data")
	}

	// Декодируем изображение (поддерживает JPEG, PNG, GIF, WebP)
	// и всегда перекодируем в чистый стандартный JPEG, чтобы исключить
	// ошибку Yandex Vision "image: unknown format" для WebP/JFIF.
	img, _, err := image.Decode(bytes.NewReader(rawBytes))
	if err == nil && img != nil {
		img = downscaleImage(img, 1280)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err == nil {
			return base64.StdEncoding.EncodeToString(buf.Bytes()), "image/jpeg", nil
		}
	}

	return base64.StdEncoding.EncodeToString(rawBytes), "image/jpeg", nil
}

func downscaleImage(img image.Image, maxSide int) image.Image {
	if img == nil || maxSide <= 0 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxSide && h <= maxSide {
		return img
	}
	newW, newH := w, h
	if w >= h {
		newW = maxSide
		newH = int(float64(h) * (float64(maxSide) / float64(w)))
	} else {
		newH = maxSide
		newW = int(float64(w) * (float64(maxSide) / float64(h)))
	}
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
	return dst
}

func shrinkRawImage(raw []byte, maxSide int, fallbackCT string) ([]byte, string) {
	if len(raw) == 0 {
		return raw, fallbackCT
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil {
		return raw, fallbackCT
	}
	img = downscaleImage(img, maxSide)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		return raw, fallbackCT
	}
	return buf.Bytes(), "image/jpeg"
}

type ModerationAdminService struct {
	repo    *repository.ProductPG
	support *SupportService
}

func NewModerationAdminService(repo *repository.ProductPG, support *SupportService) *ModerationAdminService {
	return &ModerationAdminService{repo: repo, support: support}
}

func (s *ModerationAdminService) RecheckAI(ctx context.Context) (int64, error) {
	return s.repo.ResetProductsForAIModeration(ctx)
}

func (s *ModerationAdminService) GetProductThumb(ctx context.Context, productID int32, imageIndex int, full bool) ([]byte, string, string, error) {
	_, images, err := s.repo.GetProductOwnerAndImages(ctx, productID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "", "", &AppError{404, "Товар не найден"}
		}
		return nil, "", "", err
	}
	if len(images) == 0 {
		return nil, "", "", &AppError{404, "Изображение не найдено"}
	}
	if imageIndex < 0 || imageIndex >= len(images) {
		imageIndex = 0
	}
	img0 := strings.TrimSpace(images[imageIndex])
	if img0 == "" {
		return nil, "", "", &AppError{404, "Изображение не найдено"}
	}

	maxSide := 400
	if full {
		maxSide = 1280
	}

	if strings.HasPrefix(img0, "data:") {
		commaIdx := strings.IndexByte(img0, ',')
		if commaIdx < 0 {
			return nil, "", "", &AppError{400, "Некорректный формат изображения"}
		}
		meta := img0[len("data:"):commaIdx]
		contentType := "image/jpeg"
		if semiIdx := strings.IndexByte(meta, ';'); semiIdx > 0 {
			contentType = meta[:semiIdx]
		} else if meta != "" {
			contentType = meta
		}
		raw, err := base64.StdEncoding.DecodeString(img0[commaIdx+1:])
		if err != nil {
			return nil, "", "", &AppError{400, "Ошибка декодирования изображения"}
		}
		shrunk, ct := shrinkRawImage(raw, maxSide, contentType)
		return shrunk, ct, "", nil
	}

	// Сырой base64 без data: (длинная строка без схемы URL)
	if len(img0) > 512 && !strings.HasPrefix(img0, "http://") && !strings.HasPrefix(img0, "https://") && !strings.HasPrefix(img0, "/") {
		raw, err := base64.StdEncoding.DecodeString(img0)
		if err == nil && len(raw) > 0 {
			shrunk, ct := shrinkRawImage(raw, maxSide, "image/jpeg")
			return shrunk, ct, "", nil
		}
	}

	return nil, "", img0, nil
}

func (s *ModerationAdminService) ListProducts(ctx context.Context, filter, search string, page, pageSize int) (map[string]any, error) {
	if pageSize <= 0 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}
	items, total, err := s.repo.ListProductsForModeration(ctx, filter, search, page, pageSize)
	if err != nil {
		return nil, err
	}
	pages := 0
	if total > 0 {
		pages = int(math.Ceil(float64(total) / float64(pageSize)))
	}

	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		thumbs := make([]string, 0, 1)
		if len(item.Images) > 0 && strings.TrimSpace(item.Images[0]) != "" {
			img0 := strings.TrimSpace(item.Images[0])
			if len(img0) > 512 || strings.HasPrefix(img0, "data:") {
				img0 = fmt.Sprintf("/admin/moderation/products/%d/thumb", item.ID)
			}
			thumbs = append(thumbs, img0)
		}
		result = append(result, map[string]any{
			"id":                        item.ID,
			"name":                      item.Name,
			"price":                     item.Price,
			"images":                    thumbs,
			"moderateState":             item.ModerateState,
			"moderationRejectionReason": item.ModerationRejectionReason,
			"rejectedManually":          item.RejectedManually,
			"createdAt":                 item.CreatedAt,
			"updatedAt":                 item.UpdatedAt,
			"category":                  map[string]any{"id": item.CategoryID, "name": item.CategoryName},
			"subCategory":               map[string]any{"id": item.SubCategoryID, "name": item.SubCategoryName},
			"user": map[string]any{
				"id":          item.UserID,
				"fullName":    item.UserFullName,
				"email":       item.UserEmail,
				"phoneNumber": item.UserPhoneNumber,
			},
		})
	}

	return map[string]any{
		"items": result,
		"total": total,
		"page":  page,
		"pages": pages,
	}, nil
}

func (s *ModerationAdminService) GetProduct(ctx context.Context, productID int32) (map[string]any, error) {
	item, err := s.repo.GetModerationProductByID(ctx, productID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{404, "Товар не найден"}
		}
		return nil, err
	}

	fieldValues := make([]map[string]any, 0, len(item.FieldValues))
	for _, fieldValue := range item.FieldValues {
		fieldValues = append(fieldValues, map[string]any{
			"value": fieldValue.Value,
			"field": map[string]any{
				"id":   fieldValue.FieldID,
				"name": fieldValue.Field,
			},
		})
	}

	var typeMap map[string]any
	if item.TypeID != nil {
		typeMap = map[string]any{"id": *item.TypeID, "name": item.TypeName}
	}

	safeImages := make([]string, 0, len(item.Images))
	for idx, img := range item.Images {
		trimmed := strings.TrimSpace(img)
		if len(trimmed) > 512 || strings.HasPrefix(trimmed, "data:") {
			trimmed = fmt.Sprintf("/admin/moderation/products/%d/thumb?idx=%d&full=1", item.ID, idx)
		}
		if trimmed != "" {
			safeImages = append(safeImages, trimmed)
		}
	}

	out := map[string]any{
		"id":                        item.ID,
		"name":                      item.Name,
		"price":                     item.Price,
		"description":               item.Description,
		"images":                    safeImages,
		"videoUrl":                  item.VideoURL,
		"moderateState":             item.ModerateState,
		"moderationRejectionReason": item.ModerationRejectionReason,
		"createdAt":                 item.CreatedAt,
		"updatedAt":                 item.UpdatedAt,
		"category":                  map[string]any{"id": item.CategoryID, "name": item.CategoryName},
		"subCategory":               map[string]any{"id": item.SubCategoryID, "name": item.SubCategoryName},
		"type":                      typeMap,
		"user": map[string]any{
			"id":          item.UserID,
			"fullName":    item.UserFullName,
			"email":       item.UserEmail,
			"phoneNumber": item.UserPhoneNumber,
			"profileType": item.UserProfileType,
		},
		"fieldValues": fieldValues,
	}
	appendProductLifetime(out, item.CreatedAt, nil)
	return out, nil
}

func (s *ModerationAdminService) AddAppeal(ctx context.Context, userID, productID int32, reason string) error {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return &AppError{400, "Причина апелляции обязательна"}
	}
	if len([]rune(trimmed)) > 1000 {
		return &AppError{400, "Причина апелляции не должна превышать 1000 символов"}
	}
	if err := s.repo.CreateAppeal(ctx, productID, userID, trimmed); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"reason": reason})
	uid := userID
	role := "USER"
	s.repo.InsertModerationAudit(ctx, &uid, &role, "appeal", int64(productID), "APPEAL_CREATED", payload)
	return nil
}

func (s *ModerationAdminService) Appeals(ctx context.Context, me *domain.UserEntity, onlyMine bool) ([]repository.ModerationAppealRow, error) {
	if onlyMine {
		uid := me.ID
		return s.repo.ListAppeals(ctx, &uid)
	}
	return s.repo.ListAppeals(ctx, nil)
}

func (s *ModerationAdminService) ReviewAppeal(ctx context.Context, me *domain.UserEntity, appealID int64, status string, comment *string) error {
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "APPROVED" && status != "REJECTED" {
		return &AppError{400, "status должен быть APPROVED или REJECTED"}
	}
	if err := s.repo.ReviewAppeal(ctx, appealID, me.ID, status, comment); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"status": status, "comment": comment})
	role := ""
	if me.RoleName != nil {
		role = *me.RoleName
	}
	uid := me.ID
	s.repo.InsertModerationAudit(ctx, &uid, &role, "appeal", appealID, "APPEAL_REVIEWED", payload)
	if s.support != nil {
		if targetUserID, pid, pName, err := s.repo.GetAppealInfo(ctx, appealID); err == nil && targetUserID > 0 {
			title := pName
			if title == "" {
				title = fmt.Sprintf("ID %d", pid)
			}
			var msg string
			if status == "APPROVED" {
				msg = fmt.Sprintf("✅ Ваша апелляция по товару «%s» одобрена.", title)
			} else {
				msg = fmt.Sprintf("❌ Ваша апелляция по товару «%s» отклонена.", title)
			}
			if comment != nil && strings.TrimSpace(*comment) != "" {
				msg += "\nКомментарий: " + strings.TrimSpace(*comment)
			}
			go s.support.NotifyUserBilling(context.Background(), targetUserID, msg)
		}
	}
	return nil
}

func (s *ModerationAdminService) AuditLogs(ctx context.Context, limit int) ([]map[string]any, error) {
	rows, err := s.repo.ListModerationAudit(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"id":          r.ID,
			"actorUserId": r.ActorUserID,
			"actorRole":   r.ActorRole,
			"targetType":  r.TargetType,
			"targetId":    r.TargetID,
			"action":      r.Action,
			"payload":     json.RawMessage(r.Payload),
			"createdAt":   r.CreatedAt,
		})
	}
	return out, nil
}

func (s *ModerationAdminService) Summary(ctx context.Context, days int) (map[string]any, error) {
	denied, approvedAI, appealsOpen, err := s.repo.ModerationSummary(ctx, days)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"days":        days,
		"denied":      denied,
		"approvedAI":  approvedAI,
		"appealsOpen": appealsOpen,
		"topComplaints": []map[string]any{
			{"type": "appeals_open", "count": appealsOpen},
			{"type": "denied_ads", "count": denied},
		},
	}, nil
}

func cleanupModelJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.ReplaceAll(trimmed, "```json", "")
	trimmed = strings.ReplaceAll(trimmed, "```", "")
	trimmed = strings.TrimSpace(trimmed)
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return trimmed
}

func fallbackTextResult() *TextModerationResult {
	result := &TextModerationResult{
		Category: "MANUAL",
		Reason:   textTechnicalErrorReason,
	}
	result.Details.Categorization = "OK"
	result.Details.Spam = "OK"
	result.Details.Fraud = "OK"
	result.Details.Contacts = "OK"
	return result
}

func fallbackVisionResult() *VisionModerationResult {
	return &VisionModerationResult{
		Decision: "MANUAL",
		Reason:   visionTechnicalErrorReason,
	}
}

func validTextCategory(v string) bool {
	switch v {
	case "APPROVED", "MANUAL", "DENIED":
		return true
	default:
		return false
	}
}

func validVisionDecision(v string) bool {
	switch v {
	case "APPROVED", "MANUAL", "DENIED":
		return true
	default:
		return false
	}
}

func stringPtr(v string) *string {
	return &v
}

func nullableReason(v string) *string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return &v
}

func descriptionOrDefault(v *string, fallback string) string {
	if v == nil || strings.TrimSpace(*v) == "" {
		return fallback
	}
	return *v
}

func formatReasonSuffix(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}
