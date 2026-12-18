-- Фиксируем факт проверки отзыва ИИ, чтобы воркер не отправлял один и тот же отзыв
-- со статусом MODERATE (MANUAL или ошибка ИИ) в Yandex AI каждые 30 секунд.
ALTER TABLE "Review" ADD COLUMN IF NOT EXISTS "aiCheckedAt" TIMESTAMPTZ;
