UPDATE "Message"
SET content = left(content, 2000)
WHERE char_length(content) > 2000
  AND content NOT LIKE 'data:image/%';

UPDATE "SupportMessage"
SET text = left(text, 2000)
WHERE char_length(text) > 2000
  AND text NOT LIKE 'data:image/%';

UPDATE "Review"
SET text = left(text, 2000)
WHERE text IS NOT NULL
  AND char_length(text) > 2000;
