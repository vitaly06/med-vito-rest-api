-- Объединяем дублирующиеся открытые тикеты поддержки (оставляем самый свежий по updatedAt для каждого пользователя)
WITH ranked AS (
  SELECT
    id,
    "userId",
    FIRST_VALUE(id) OVER (PARTITION BY "userId" ORDER BY "updatedAt" DESC, id DESC) AS keep_id,
    ROW_NUMBER() OVER (PARTITION BY "userId" ORDER BY "updatedAt" DESC, id DESC) AS rn
  FROM "SupportTicket"
  WHERE status IN ('OPEN', 'IN_PROGRESS')
)
UPDATE "SupportMessage" m
SET "ticketId" = r.keep_id
FROM ranked r
WHERE m."ticketId" = r.id AND r.rn > 1;

WITH ranked AS (
  SELECT
    id,
    ROW_NUMBER() OVER (PARTITION BY "userId" ORDER BY "updatedAt" DESC, id DESC) AS rn
  FROM "SupportTicket"
  WHERE status IN ('OPEN', 'IN_PROGRESS')
)
DELETE FROM "SupportTicket" t
USING ranked r
WHERE t.id = r.id AND r.rn > 1;
