package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	"med-vito/api-go/internal/pkg/imgutil"
	"med-vito/api-go/internal/pkg/s3client"
	"med-vito/api-go/internal/rbac"
	"med-vito/api-go/internal/repository"
)

var (
	validTicketThemes = map[string]bool{
		"TECHNICAL_ISSUE": true, "ACCOUNT_PROBLEM": true, "PAYMENT_ISSUE": true,
		"PRODUCT_QUESTION": true, "COMPLAINT": true, "SUGGESTION": true, "OTHER": true,
	}
	validTicketPriority = map[string]bool{
		"LOW": true, "MEDIUM": true, "HIGH": true, "URGENT": true,
	}
	validTicketStatus = map[string]bool{
		"OPEN": true, "IN_PROGRESS": true, "RESOLVED": true, "CLOSED": true,
	}
)

// WSMessageNotifier — колбэк, вызывается при каждом новом сообщении.
// ownerID — владелец тикета (пользователь).
type WSMessageNotifier func(ownerID int32, ticketID int32, msg *repository.SupportMessageOut)

type SupportService struct {
	repo        *repository.SupportPG
	rdb         *redis.Client
	s3          *s3client.Client
	onNewMsg    WSMessageNotifier
	onUserNotif func(ctx context.Context, userID int32, text string)
}

// SetWSNotifier устанавливает хук для WS-бродкаста.
func (s *SupportService) SetWSNotifier(fn WSMessageNotifier) {
	s.onNewMsg = fn
}

// SetNotificationDelegate redirects user action/system notifications to the separate notifications chat.
func (s *SupportService) SetNotificationDelegate(fn func(ctx context.Context, userID int32, text string)) {
	s.onUserNotif = fn
}

const supportCenterDisplayName = "Служба поддержки"

func maskSupportMessageForUser(m *repository.SupportMessageOut, ticketOwnerID int32) {
	isStaff := m.AuthorID != ticketOwnerID
	if !isStaff && m.Author.Role != nil {
		name := m.Author.Role.Name
		if rbac.HasMinRole(&name, 70) {
			isStaff = true
		}
	}
	if isStaff {
		m.Author.FullName = supportCenterDisplayName
		m.Author.Email = ""
	}
}

func maskTicketModeratorForUser(t *repository.SupportTicketFull) {
	if t.Moderator != nil {
		t.Moderator.FullName = supportCenterDisplayName
		t.Moderator.Email = ""
	}
}

func NewSupportService(repo *repository.SupportPG, rdb *redis.Client, s3 *s3client.Client) *SupportService {
	return &SupportService{repo: repo, rdb: rdb, s3: s3}
}

func validateSupportMessageText(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return &AppError{400, "Сообщение обязательно"}
	}
	if strings.HasPrefix(trimmed, "data:image/") ||
		strings.HasPrefix(trimmed, "http://") ||
		strings.HasPrefix(trimmed, "https://") ||
		strings.HasPrefix(trimmed, "/uploads/") {
		if len(trimmed) > 10*1024*1024 {
			return &AppError{400, "Изображение не должно превышать 10 МБ"}
		}
		return nil
	}
	if utf8.RuneCountInString(trimmed) > 2000 {
		return &AppError{400, "Сообщение не должно превышать 2000 символов"}
	}
	return nil
}

func (s *SupportService) CreateTicket(ctx context.Context, userID int32, theme, subject, message, priority string) (*repository.SupportTicketFull, error) {
	theme = strings.TrimSpace(theme)
	if !validTicketThemes[theme] {
		return nil, &AppError{400, "Некорректная тема обращения"}
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return nil, &AppError{400, "Заголовок обязателен"}
	}
	if utf8.RuneCountInString(subject) > 200 {
		return nil, &AppError{400, "Заголовок не должен превышать 200 символов"}
	}
	message, isImage, err := s.prepareSupportMessage(ctx, userID, message)
	if err != nil {
		return nil, err
	}
	priority = strings.TrimSpace(priority)
	if priority == "" {
		priority = "MEDIUM"
	}
	if !validTicketPriority[priority] {
		return nil, &AppError{400, "Некорректный приоритет"}
	}
	t, err := s.repo.CreateTicket(ctx, userID, theme, subject, priority, message)
	if err == nil && isImage {
		recordChatImageSent(ctx, s.rdb, userID)
	}
	return t, err
}

func (s *SupportService) prepareSupportMessage(ctx context.Context, userID int32, text string) (string, bool, error) {
	if err := checkAndRecordChatMessageRateLimit(ctx, s.rdb, userID); err != nil {
		return "", false, err
	}
	text = strings.TrimSpace(text)
	if err := validateSupportMessageText(text); err != nil {
		return "", false, err
	}
	if strings.HasPrefix(text, "data:image/") {
		if err := checkChatImageLimit(ctx, s.rdb, userID); err != nil {
			return "", false, err
		}
		name, ct, cleanBytes, err := imgutil.StripMetadataToBytesFromDataURL(text)
		if err != nil {
			return "", false, &AppError{400, "Некорректное изображение"}
		}
		if s.s3 != nil {
			if url, err := s.s3.Upload(ctx, "chat", name, ct, cleanBytes); err == nil {
				return url, true, nil
			}
		}
		cleaned, err := imgutil.StripMetadataFromDataURL(text)
		if err != nil {
			return "", false, &AppError{400, "Некорректное изображение"}
		}
		return cleaned, true, nil
	}
	return text, false, nil
}

type TicketWithMessages struct {
	repository.SupportTicketFull
	Messages []repository.SupportMessageOut `json:"messages"`
}

func (s *SupportService) GetTicket(ctx context.Context, ticketID, userID int32, isModerator bool) (*TicketWithMessages, error) {
	t, err := s.repo.GetTicketFull(ctx, ticketID)
	if errors.Is(err, repository.ErrSupportTicketNotFound) {
		return nil, &AppError{404, "Тикет не найден"}
	}
	if err != nil {
		return nil, err
	}
	if !isModerator && t.UserID != userID {
		return nil, &AppError{403, "Нет доступа к этому тикету"}
	}
	msgs, err := s.repo.ListMessagesForTicket(ctx, ticketID)
	if err != nil {
		return nil, err
	}
	if isModerator {
		_ = s.repo.MarkTicketAdminRead(ctx, ticketID)
	}
	if !isModerator {
		for i := range msgs {
			maskSupportMessageForUser(&msgs[i], t.UserID)
		}
		maskTicketModeratorForUser(t)
	}
	return &TicketWithMessages{SupportTicketFull: *t, Messages: msgs}, nil
}

func (s *SupportService) GetUserTickets(ctx context.Context, userID int32, page, limit int, status, priority, theme *string, search *string) (map[string]any, error) {
	if err := validateOptionalFilters(status, priority, theme); err != nil {
		return nil, err
	}
	list, total, err := s.repo.ListTickets(ctx, &userID, status, priority, theme, search, false, page, limit)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].LastMessage != nil && list[i].LastMessage.AuthorID != list[i].UserID {
			list[i].LastMessage.Author.FullName = supportCenterDisplayName
			list[i].LastMessage.Author.Email = ""
		}
		maskTicketModeratorForUser(&list[i].SupportTicketFull)
	}
	return listTicketsResponse(list, total, page, limit), nil
}

func (s *SupportService) GetAllTickets(ctx context.Context, page, limit int, status, priority, theme *string, search *string) (map[string]any, error) {
	if err := validateOptionalFilters(status, priority, theme); err != nil {
		return nil, err
	}
	list, total, err := s.repo.ListTickets(ctx, nil, status, priority, theme, search, true, page, limit)
	if err != nil {
		return nil, err
	}
	return listTicketsResponse(list, total, page, limit), nil
}

func validateOptionalFilters(status, priority, theme *string) error {
	if status != nil && *status != "" && !validTicketStatus[*status] {
		return &AppError{400, "Некорректный статус тикета"}
	}
	if priority != nil && *priority != "" && !validTicketPriority[*priority] {
		return &AppError{400, "Некорректный приоритет"}
	}
	if theme != nil && *theme != "" && !validTicketThemes[*theme] {
		return &AppError{400, "Некорректная тема"}
	}
	return nil
}

func listTicketsResponse(list []repository.SupportTicketListItem, total, page, limit int) map[string]any {
	if limit < 1 {
		limit = 10
	}
	pages := int(math.Ceil(float64(total) / float64(limit)))
	return map[string]any{
		"tickets": list,
		"pagination": map[string]any{
			"page":       page,
			"limit":      limit,
			"total":      total,
			"totalPages": pages,
		},
	}
}

func (s *SupportService) SendMessage(ctx context.Context, ticketID, userID int32, text string, isModerator bool) (*repository.SupportMessageOut, error) {
	text, isImage, err := s.prepareSupportMessage(ctx, userID, text)
	if err != nil {
		return nil, err
	}
	ownerID, st, err := s.repo.GetTicketOwnerID(ctx, ticketID)
	if errors.Is(err, repository.ErrSupportTicketNotFound) {
		return nil, &AppError{404, "Тикет не найден"}
	}
	if err != nil {
		return nil, err
	}
	if !isModerator && ownerID != userID {
		return nil, &AppError{403, "Нет доступа к этому тикету"}
	}
	if st == "CLOSED" {
		return nil, &AppError{400, "Нельзя отправлять сообщения в закрытый тикет"}
	}
	msg, err := s.repo.SendMessageTx(ctx, ticketID, userID, text, isModerator, st)
	if err == nil {
		if isImage {
			recordChatImageSent(ctx, s.rdb, userID)
		}
		if s.onNewMsg != nil {
			wsMsg := *msg
			maskSupportMessageForUser(&wsMsg, ownerID)
			s.onNewMsg(ownerID, ticketID, &wsMsg)
		}
	}
	return msg, err
}

func (s *SupportService) UpdateTicket(ctx context.Context, ticketID, moderatorID int32, status, priority *string) (*repository.SupportTicketFull, error) {
	if status != nil && *status != "" && !validTicketStatus[*status] {
		return nil, &AppError{400, "Некорректный статус тикета"}
	}
	if priority != nil && *priority != "" && !validTicketPriority[*priority] {
		return nil, &AppError{400, "Некорректный приоритет"}
	}
	var stPtr, prPtr *string
	if status != nil && *status != "" {
		stPtr = status
	}
	if priority != nil && *priority != "" {
		prPtr = priority
	}
	t, err := s.repo.UpdateTicket(ctx, ticketID, moderatorID, stPtr, prPtr)
	if errors.Is(err, repository.ErrSupportTicketNotFound) {
		return nil, &AppError{404, "Тикет не найден"}
	}
	return t, err
}

func (s *SupportService) AssignTicket(ctx context.Context, ticketID, moderatorID int32) (*repository.SupportTicketFull, error) {
	t, err := s.repo.AssignTicket(ctx, ticketID, moderatorID)
	if errors.Is(err, repository.ErrSupportTicketNotFound) {
		return nil, &AppError{404, "Тикет не найден"}
	}
	return t, err
}

func (s *SupportService) TicketStats(ctx context.Context) (*repository.SupportStats, error) {
	return s.repo.TicketStats(ctx)
}

// NotifyUserBilling — уведомление о лимите/списании в чат «Служба поддержки».
// NotifyUserBilling — уведомление о действиях с объявлениями, баннерами, модерацией и списаниях.
// Направляется в отдельный чат уведомлений (не в техподдержку), если делегат задан.
func (s *SupportService) NotifyUserBilling(ctx context.Context, userID int32, text string) {
	text = strings.TrimSpace(text)
	if text == "" || userID <= 0 {
		return
	}
	if s.onUserNotif != nil {
		s.onUserNotif(ctx, userID, text)
		return
	}
	staffID, err := s.repo.FirstStaffUserID(ctx)
	if err != nil {
		log.Printf("support notify: FirstStaffUserID error for user=%d: %v", userID, err)
		return
	}
	ticketID, msg, err := s.repo.PostStaffNotification(ctx, userID, staffID, text)
	if err != nil {
		log.Printf("support notify: PostStaffNotification error for user=%d: %v", userID, err)
		return
	}
	if msg != nil && s.onNewMsg != nil {
		wsMsg := *msg
		maskSupportMessageForUser(&wsMsg, userID)
		s.onNewMsg(userID, ticketID, &wsMsg)
	}
}


func (s *SupportService) MarkTicketRead(ctx context.Context, ticketID int32) error {
	return s.repo.MarkTicketAdminRead(ctx, ticketID)
}

func (s *SupportService) StartAdminTicket(ctx context.Context, adminID, targetUserID int32, subject, message string) (*repository.SupportTicketFull, error) {
	if targetUserID <= 0 {
		return nil, &AppError{400, "Укажите пользователя"}
	}
	exists, err := s.repo.UserExists(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, &AppError{404, "Пользователь не найден"}
	}

	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "Диалог со службой поддержки"
	}

	// 1. Проверяем, есть ли уже активный тикет с этим пользователем
	existingID, err := s.repo.FindActiveTicketByUser(ctx, targetUserID)
	if err != nil {
		return nil, err
	}

	if existingID > 0 {
		// Чат уже есть: если передано сообщение, отправляем его в существующий чат
		msgTrim := strings.TrimSpace(message)
		if msgTrim != "" {
			if _, sendErr := s.SendMessage(ctx, existingID, adminID, msgTrim, true); sendErr != nil {
				return nil, sendErr
			}
		}
		return s.repo.GetTicketFull(ctx, existingID)
	}

	// 2. Чата нет — создаем новый тикет
	ticket, err := s.repo.CreateTicketForUserByAdmin(ctx, targetUserID, adminID, "OTHER", subject, "MEDIUM", message)
	if err != nil {
		return nil, err
	}

	return ticket, nil
}

func (s *SupportService) CreateGuestTicket(ctx context.Context, guestToken, name, contact, message string) (string, *TicketWithMessages, error) {
	msgTrim := strings.TrimSpace(message)
	if msgTrim == "" {
		return "", nil, &AppError{400, "Напишите сообщение"}
	}
	contactTrim := strings.TrimSpace(contact)
	nameTrim := strings.TrimSpace(name)

	displayName := nameTrim
	if displayName == "" && contactTrim != "" {
		displayName = contactTrim
	} else if displayName != "" && contactTrim != "" {
		displayName = fmt.Sprintf("%s (%s)", displayName, contactTrim)
	}

	uid, token, err := s.repo.FindOrCreateGuestUser(ctx, guestToken, displayName)
	if err != nil {
		return "", nil, err
	}

	subject := "Обращение гостя"
	if contactTrim != "" {
		subject = "Обращение гостя: " + contactTrim
	}
	body := msgTrim
	if contactTrim != "" && guestToken == "" {
		body = fmt.Sprintf("Контакт для связи: %s\n\n%s", contactTrim, msgTrim)
	}

	existingID, err := s.repo.FindActiveTicketByUser(ctx, uid)
	if err != nil {
		return "", nil, err
	}
	var ticketID int32
	if existingID > 0 {
		if _, err := s.SendMessage(ctx, existingID, uid, msgTrim, false); err != nil {
			return "", nil, err
		}
		ticketID = existingID
	} else {
		created, err := s.CreateTicket(ctx, uid, "OTHER", subject, body, "")
		if err != nil {
			return "", nil, err
		}
		ticketID = created.ID
	}

	twm, err := s.GetTicket(ctx, ticketID, uid, false)
	if err != nil {
		return "", nil, err
	}
	return token, twm, nil
}

func (s *SupportService) GetGuestTicket(ctx context.Context, guestToken string) (*TicketWithMessages, error) {
	uid, err := s.repo.FindGuestUserIDByToken(ctx, guestToken)
	if err != nil {
		if errors.Is(err, repository.ErrSupportTicketNotFound) {
			return nil, &AppError{404, "Обращение не найдено"}
		}
		return nil, err
	}
	tid, err := s.repo.FindActiveTicketByUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	if tid == 0 {
		return nil, &AppError{404, "Обращение не найдено"}
	}
	return s.GetTicket(ctx, tid, uid, false)
}

func (s *SupportService) SendGuestMessage(ctx context.Context, guestToken, text string) (*repository.SupportMessageOut, error) {
	uid, err := s.repo.FindGuestUserIDByToken(ctx, guestToken)
	if err != nil {
		if errors.Is(err, repository.ErrSupportTicketNotFound) {
			return nil, &AppError{404, "Обращение не найдено"}
		}
		return nil, err
	}
	tid, err := s.repo.FindActiveTicketByUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	if tid == 0 {
		created, err := s.CreateTicket(ctx, uid, "OTHER", "Обращение гостя", text, "")
		if err != nil {
			return nil, err
		}
		twm, err := s.GetTicket(ctx, created.ID, uid, false)
		if err != nil || len(twm.Messages) == 0 {
			return nil, err
		}
		last := twm.Messages[len(twm.Messages)-1]
		return &last, nil
	}
	return s.SendMessage(ctx, tid, uid, text, false)
}


