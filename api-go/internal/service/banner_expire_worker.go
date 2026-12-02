package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"med-vito/api-go/internal/repository"
)

type BannerExpireWorker struct {
	repo     *repository.BannerPG
	support  *SupportService
	interval time.Duration
}

func NewBannerExpireWorker(repo *repository.BannerPG, support *SupportService) *BannerExpireWorker {
	return &BannerExpireWorker{
		repo:     repo,
		support:  support,
		interval: 5 * time.Minute,
	}
}

func (w *BannerExpireWorker) Start(ctx context.Context) {
	log.Printf("banner expiry worker: started")
	go w.run(ctx)
}

func (w *BannerExpireWorker) run(ctx context.Context) {
	w.tick(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Printf("banner expiry worker: stopped")
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *BannerExpireWorker) tick(ctx context.Context) {
	expired, err := w.repo.ExpireOutdatedBanners(ctx)
	if err != nil {
		log.Printf("banner expiry worker error: %v", err)
		return
	}
	if len(expired) > 0 {
		log.Printf("banner expiry worker: expired %d banner(s)", len(expired))
		if w.support != nil {
			for _, b := range expired {
				msg := fmt.Sprintf("⏳ Срок размещения вашего рекламного баннера «%s» истёк. Баннер снят с публикации.", b.Name)
				go w.support.NotifyUserBilling(context.Background(), b.UserID, msg)
			}
		}
	}
}
