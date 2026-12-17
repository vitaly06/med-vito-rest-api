package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"med-vito/api-go/internal/config"
	mailpkg "med-vito/api-go/internal/pkg/mail"
	"med-vito/api-go/internal/repository"
)

// ProductExpiryWorker — фоновый воркер, деактивирующий объявления старше 30 дней.
type ProductExpiryWorker struct {
	cfg          config.Config
	repo         *repository.ProductPG
	support      *SupportService
	httpClient   *http.Client
	pollInterval time.Duration
}

func NewProductExpiryWorker(cfg config.Config, repo *repository.ProductPG, support *SupportService) *ProductExpiryWorker {
	return &ProductExpiryWorker{
		cfg:          cfg,
		repo:         repo,
		support:      support,
		httpClient:   &http.Client{Timeout: 15 * time.Second},
		pollInterval: 1 * time.Hour,
	}
}

// StartExpiryWorker запускает воркер в фоновой горутине.
func (w *ProductExpiryWorker) StartExpiryWorker(ctx context.Context) {
	go func() {
		log.Println("product expiry worker: started")
		// Первый прогон при запуске сервера.
		w.runOnce(ctx)
		ticker := time.NewTicker(w.pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Println("product expiry worker: stopped")
				return
			case <-ticker.C:
				w.runOnce(ctx)
			}
		}
	}()
}

func (w *ProductExpiryWorker) runOnce(ctx context.Context) {
	w.notifyExpiringSoon(ctx)
	w.deactivateExpired(ctx)
}

func (w *ProductExpiryWorker) deactivateExpired(ctx context.Context) {
	expired, err := w.repo.ExpireProducts(ctx)
	if err != nil {
		log.Printf("product expiry worker: ExpireProducts error: %v", err)
		return
	}
	if len(expired) == 0 {
		return
	}
	log.Printf("product expiry worker: deactivated %d expired product(s)", len(expired))
	for _, p := range expired {
		log.Printf("product expiry worker: deactivated product #%d «%s» (userId=%d)", p.ID, p.Name, p.UserID)
		msg := fmt.Sprintf(
			"⏰ Ваше объявление «%s» (ID %d) автоматически снято с публикации — истёк 30-дневный срок размещения.\n\n"+
				"Чтобы вернуть объявление в продажу и продлить его на 30 дней, перейдите в личный кабинет → «Мои объявления» и нажмите на значок «глаз» (вернуть в продажу) на карточке.",
			p.Name, p.ID,
		)
		if w.support != nil {
			go w.support.NotifyUserBilling(context.Background(), p.UserID, msg)
		}
	}
}

// notifyExpiringSoon отправляет предупреждение ОДИН раз на объявление (ClaimExpiringNotices помечает его)
// и ОДНИМ сообщением на продавца — со списком всех его объявлений, чтобы не спамить почту.
func (w *ProductExpiryWorker) notifyExpiringSoon(ctx context.Context) {
	expiring, err := w.repo.ClaimExpiringNotices(ctx)
	if err != nil {
		log.Printf("product expiry worker: ClaimExpiringNotices error: %v", err)
		return
	}
	if len(expiring) == 0 {
		return
	}

	type userBatch struct {
		email string
		items []repository.ExpiringProductRow
	}
	batches := map[int32]*userBatch{}
	var order []int32
	for _, p := range expiring {
		b, ok := batches[p.UserID]
		if !ok {
			b = &userBatch{email: strings.TrimSpace(p.Email)}
			batches[p.UserID] = b
			order = append(order, p.UserID)
		}
		b.items = append(b.items, p)
	}

	const maxListed = 10
	for _, uid := range order {
		b := batches[uid]
		log.Printf("product expiry worker: expiring soon userId=%d products=%d", uid, len(b.items))

		var textList, htmlList strings.Builder
		for i, p := range b.items {
			if i >= maxListed {
				more := len(b.items) - maxListed
				textList.WriteString(fmt.Sprintf("…и ещё %d\n", more))
				htmlList.WriteString(fmt.Sprintf("<li>…и ещё %d</li>", more))
				break
			}
			name := productExpiryTruncate(p.Name, 60)
			textList.WriteString(fmt.Sprintf("• «%s» (ID %d)\n", name, p.ID))
			htmlList.WriteString(fmt.Sprintf("<li><b>«%s»</b> (ID %d)</li>", name, p.ID))
		}

		if w.support != nil {
			msg := "⚠️ Через 3 дня истекает срок размещения объявлений:\n" + textList.String() +
				"\nЧтобы продлить, откройте «Мои объявления» и нажмите кнопку «Продлить» на карточке."
			go w.support.NotifyUserBilling(context.Background(), uid, msg)
		}
		if b.email != "" && !strings.HasSuffix(b.email, "@oauth.local") {
			go w.sendMail(b.email,
				"Срок размещения объявлений истекает через 3 дня — TorguiSam.ru",
				"<p>Здравствуйте!</p>"+
					"<p>Через 3 дня будут автоматически сняты с публикации объявления (истекает 30-дневный срок размещения):</p>"+
					"<ul>"+htmlList.String()+"</ul>"+
					"<p>Чтобы продлить размещение, <a href=\"https://torguisam.ru/profile/my-products\">откройте «Мои объявления»</a>"+
					" и нажмите кнопку «Продлить» на карточке объявления.</p>"+
					"<p>Это письмо отправляется один раз для каждого объявления.</p>"+
					"<p>С уважением, команда TorguiSam.ru</p>",
			)
		}
	}
}

func (w *ProductExpiryWorker) sendSMS(phone, message string) {
	phone = strings.TrimSpace(phone)
	message = strings.TrimSpace(message)
	if phone == "" || message == "" {
		return
	}
	if bearer := strings.TrimSpace(w.cfg.MTSBearer); bearer != "" {
		body := map[string]any{
			"submits": []any{map[string]any{"msid": phone, "message": message}},
			"naming":  "Torguisamru",
		}
		b, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			"https://api.mts.ru/client-omni-adapter_production/1.0.2/mcom/messageManagement/messages",
			bytes.NewReader(b))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+bearer)
			resp, err := w.httpClient.Do(req)
			if err != nil {
				log.Printf("product expiry worker: sms(mts) failed phone=%s err=%v", phone, err)
			} else {
				_ = resp.Body.Close()
			}
		}
		return
	}
	if apiKey := strings.TrimSpace(w.cfg.NotisendAPIKey); apiKey != "" {
		u := "https://sms.notisend.ru/api/message/send?project=" + url.QueryEscape(w.cfg.NotisendProject) +
			"&message=" + url.QueryEscape(message) +
			"&recipients=" + url.QueryEscape(phone) +
			"&apikey=" + url.QueryEscape(apiKey)
		resp, err := w.httpClient.Get(u)
		if err != nil {
			log.Printf("product expiry worker: sms(notisend) failed phone=%s err=%v", phone, err)
			return
		}
		_ = resp.Body.Close()
	}
}

func (w *ProductExpiryWorker) sendMail(toEmail, subject, html string) {
	toEmail = strings.TrimSpace(toEmail)
	if toEmail == "" || strings.TrimSpace(w.cfg.SMTPHost) == "" {
		return
	}
	if err := mailpkg.SendHTMLSmart(
		w.cfg.SMTPHost, w.cfg.SMTPPort, w.cfg.SMTPUser, w.cfg.SMTPPassword,
		w.cfg.SMTPFrom, toEmail, subject, html, w.cfg.SMTPSecure, w.cfg.SMTPTLSInsecure,
	); err != nil {
		log.Printf("product expiry worker: mail failed to=%s err=%v", toEmail, err)
	}
}

func productExpiryTruncate(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
