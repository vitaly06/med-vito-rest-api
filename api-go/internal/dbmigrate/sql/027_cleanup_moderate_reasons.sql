UPDATE "Product"
SET "moderationRejectionReason" = NULL,
    "rejectedManually" = false
WHERE "moderateState" = 'MODERATE'::"ProductModerate"
  AND ("moderationRejectionReason" IS NOT NULL OR "rejectedManually" = true);
