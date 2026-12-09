package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	chatImageMaxPerHour = 20
	chatImageWindow     = time.Hour
	chatImageKeyPrefix  = "chat:img_limit:"

	chatMsgMaxPerWindow = 30
	chatMsgWindow       = 10 * time.Second
	chatMsgKeyPrefix    = "chat:msg_limit:"
)

// checkAndRecordChatMessageRateLimit limits bursts of chat messages per user (30 per 10s).
func checkAndRecordChatMessageRateLimit(ctx context.Context, rdb *redis.Client, userID int32) error {
	if rdb == nil || userID <= 0 {
		return nil
	}
	key := fmt.Sprintf("%s%d", chatMsgKeyPrefix, userID)
	now := time.Now()
	cutoff := float64(now.Add(-chatMsgWindow).UnixNano())
	_ = rdb.ZRemRangeByScore(ctx, key, "-inf", fmt.Sprintf("%f", cutoff)).Err()
	cnt, err := rdb.ZCard(ctx, key).Result()
	if err == nil && cnt >= chatMsgMaxPerWindow {
		return &AppError{429, "Слишком много сообщений. Подождите несколько секунд"}
	}
	member := fmt.Sprintf("%d:%s", now.UnixNano(), uuid.NewString())
	_ = rdb.ZAdd(ctx, key, redis.Z{Score: float64(now.UnixNano()), Member: member}).Err()
	_ = rdb.Expire(ctx, key, chatMsgWindow+time.Second).Err()
	return nil
}

// checkChatImageLimit verifies that userID has sent fewer than 20 chat images in the last hour.
func checkChatImageLimit(ctx context.Context, rdb *redis.Client, userID int32) error {
	if rdb == nil || userID <= 0 {
		return nil
	}
	key := fmt.Sprintf("%s%d", chatImageKeyPrefix, userID)
	cutoff := float64(time.Now().Add(-chatImageWindow).UnixNano())
	if err := rdb.ZRemRangeByScore(ctx, key, "-inf", fmt.Sprintf("%f", cutoff)).Err(); err != nil {
		return nil
	}
	cnt, err := rdb.ZCard(ctx, key).Result()
	if err != nil {
		return nil
	}
	if cnt >= chatImageMaxPerHour {
		return &AppError{429, "Превышен лимит отправки изображений в чатах: максимум 20 фото в час"}
	}
	return nil
}

// recordChatImageSent records a successfully validated/sent chat image in the 1-hour sliding window.
func recordChatImageSent(ctx context.Context, rdb *redis.Client, userID int32) {
	if rdb == nil || userID <= 0 {
		return
	}
	key := fmt.Sprintf("%s%d", chatImageKeyPrefix, userID)
	now := time.Now()
	member := fmt.Sprintf("%d:%s", now.UnixNano(), uuid.NewString())
	_ = rdb.ZAdd(ctx, key, redis.Z{Score: float64(now.UnixNano()), Member: member}).Err()
	_ = rdb.Expire(ctx, key, chatImageWindow+time.Minute).Err()
}
