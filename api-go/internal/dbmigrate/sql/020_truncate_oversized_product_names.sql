UPDATE "Product"
SET name = left(name, 200),
    "updatedAt" = NOW()
WHERE char_length(name) > 200;
