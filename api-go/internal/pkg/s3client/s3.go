package s3client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"

	"med-vito/api-go/internal/pkg/imgutil"
)

// Client — S3-совместимое хранилище (Beget и т.п.), как Nest S3Service.
type Client struct {
	bucket              string
	publicBase          string
	svc                 *s3.Client
	backup              *Client
	backupRetentionDays int
}

// SetBackup attaches a secondary S3 client (e.g. Timeweb S3) with rolling retention in days.
func (c *Client) SetBackup(backup *Client, retentionDays int) {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	c.backup = backup
	c.backupRetentionDays = retentionDays
}

// New создаёт клиент; publicBase — префикс публичного URL (как в Nest).
func New(endpoint, region, bucket, accessKey, secretKey, publicBase string) (*Client, error) {
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("нужны S3_ACCESS_KEY и S3_SECRET_KEY")
	}
	if bucket == "" {
		return nil, fmt.Errorf("нужен S3_BUCKET_NAME")
	}
	if endpoint == "" {
		endpoint = "https://s3.ru1.storage.beget.cloud"
	}
	if region == "" {
		region = "ru1"
	}
	if publicBase == "" {
		publicBase = endpoint
	}
	if publicBase == "" {
		publicBase = "https://s3.ru1.storage.beget.cloud"
	}
	publicBase = strings.TrimRight(publicBase, "/")

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
		awsconfig.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired),
		awsconfig.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired),
	)
	if err != nil {
		return nil, err
	}
	svc := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})

	return &Client{bucket: bucket, publicBase: publicBase, svc: svc}, nil
}

// Upload загружает байты в папку (например users/) и возвращает публичный URL как в Nest.
func (c *Client) Upload(ctx context.Context, folder, originalName, contentType string, body []byte) (string, error) {
	var err error
	originalName, contentType, body, err = imgutil.StripMetadataAndCompress(originalName, contentType, body)
	if err != nil {
		return "", err
	}

	ext := "bin"
	if i := strings.LastIndex(originalName, "."); i >= 0 && i < len(originalName)-1 {
		ext = strings.ToLower(strings.TrimSpace(originalName[i+1:]))
	}
	key := fmt.Sprintf("%s/%s.%s", strings.Trim(folder, "/"), uuid.NewString(), ext)
	ct := contentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	_, err = c.svc.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentType:   aws.String(ct),
		ContentLength: aws.Int64(int64(len(body))),
	})
	if err != nil {
		return "", err
	}
	if c.backup != nil {
		bodyCopy := append([]byte(nil), body...)
		backupKey := time.Now().UTC().Format("2006-01-02") + "/" + key
		go c.uploadBackup(backupKey, ct, bodyCopy)
	}
	return fmt.Sprintf("%s/%s/%s", c.publicBase, c.bucket, key), nil
}

func (c *Client) uploadBackup(backupKey, ct string, body []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := c.backup.svc.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.backup.bucket),
		Key:           aws.String(backupKey),
		Body:          bytes.NewReader(body),
		ContentType:   aws.String(ct),
		ContentLength: aws.Int64(int64(len(body))),
	})
	if err != nil {
		log.Printf("s3 backup upload failed key=%s: %v", backupKey, err)
	}
}

// StartBackupSyncAndCleanupWorker runs immediately and every 6 hours to:
// 1) delete objects in backup S3 older than backupRetentionDays (30 days),
// 2) sync recent (<= backupRetentionDays) objects from primary S3 to backup S3.
func (c *Client) StartBackupSyncAndCleanupWorker(ctx context.Context) {
	if c == nil || c.backup == nil {
		return
	}
	go func() {
		log.Printf("s3 backup worker: started (retention=%d days)", c.backupRetentionDays)
		c.runBackupSyncAndCleanup(ctx)
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Printf("s3 backup worker: stopped")
				return
			case <-ticker.C:
				c.runBackupSyncAndCleanup(ctx)
			}
		}
	}()
}

func (c *Client) runBackupSyncAndCleanup(ctx context.Context) {
	days := c.backupRetentionDays
	if days <= 0 {
		days = 30
	}
	now := time.Now().UTC()
	cutoffDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -days)

	existingBackupKeys := make(map[string]struct{})
	var toDelete []s3types.ObjectIdentifier

	backupPaginator := s3.NewListObjectsV2Paginator(c.backup.svc, &s3.ListObjectsV2Input{
		Bucket: aws.String(c.backup.bucket),
	})
	for backupPaginator.HasMorePages() {
		page, err := backupPaginator.NextPage(ctx)
		if err != nil {
			log.Printf("s3 backup list error: %v", err)
			return
		}
		for _, obj := range page.Contents {
			if obj.Key == nil {
				continue
			}
			k := *obj.Key
			expired := false
			if len(k) >= 11 && k[10] == '/' {
				if day, parseErr := time.Parse("2006-01-02", k[:10]); parseErr == nil {
					if day.Before(cutoffDay) {
						expired = true
					}
				}
			} else if obj.LastModified != nil && obj.LastModified.UTC().Before(cutoffDay) {
				expired = true
			}
			if expired {
				toDelete = append(toDelete, s3types.ObjectIdentifier{Key: aws.String(k)})
			} else {
				existingBackupKeys[k] = struct{}{}
			}
		}
	}

	for i := 0; i < len(toDelete); i += 1000 {
		end := i + 1000
		if end > len(toDelete) {
			end = len(toDelete)
		}
		_, err := c.backup.svc.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(c.backup.bucket),
			Delete: &s3types.Delete{Objects: toDelete[i:end], Quiet: aws.Bool(true)},
		})
		if err != nil {
			log.Printf("s3 backup delete expired error: %v", err)
		}
	}
	if len(toDelete) > 0 {
		log.Printf("s3 backup worker: deleted %d expired object(s) older than %d days", len(toDelete), days)
	}

	primaryPaginator := s3.NewListObjectsV2Paginator(c.svc, &s3.ListObjectsV2Input{
		Bucket: aws.String(c.bucket),
	})
	synced := 0
	for primaryPaginator.HasMorePages() {
		page, err := primaryPaginator.NextPage(ctx)
		if err != nil {
			log.Printf("s3 primary list error during backup sync: %v", err)
			return
		}
		for _, obj := range page.Contents {
			if ctx.Err() != nil {
				return
			}
			if obj.Key == nil || obj.LastModified == nil {
				continue
			}
			lm := obj.LastModified.UTC()
			if lm.Before(cutoffDay) {
				continue
			}
			origKey := *obj.Key
			if !strings.HasPrefix(origKey, "products/") &&
				!strings.HasPrefix(origKey, "users/") &&
				!strings.HasPrefix(origKey, "banners/") &&
				!strings.HasPrefix(origKey, "chat/") {
				continue
			}
			targetKey := lm.Format("2006-01-02") + "/" + origKey
			if _, ok := existingBackupKeys[targetKey]; ok {
				continue
			}
			getOut, err := c.svc.GetObject(ctx, &s3.GetObjectInput{
				Bucket: aws.String(c.bucket),
				Key:    aws.String(origKey),
			})
			if err != nil {
				continue
			}
			raw, readErr := io.ReadAll(getOut.Body)
			_ = getOut.Body.Close()
			if readErr != nil || len(raw) == 0 {
				continue
			}
			ct := "application/octet-stream"
			if getOut.ContentType != nil && *getOut.ContentType != "" {
				ct = *getOut.ContentType
			}
			_, putErr := c.backup.svc.PutObject(ctx, &s3.PutObjectInput{
				Bucket:        aws.String(c.backup.bucket),
				Key:           aws.String(targetKey),
				Body:          bytes.NewReader(raw),
				ContentType:   aws.String(ct),
				ContentLength: aws.Int64(int64(len(raw))),
			})
			if putErr != nil {
				log.Printf("s3 backup sync put error key=%s: %v", targetKey, putErr)
				continue
			}
			existingBackupKeys[targetKey] = struct{}{}
			synced++
		}
	}
	if synced > 0 {
		log.Printf("s3 backup worker: synced %d object(s) from primary S3", synced)
	}
}

// DeleteByURL удаляет объект по полному URL или по ключу (без http).
func (c *Client) DeleteByURL(ctx context.Context, fileURL string) error {
	key, err := extractObjectKey(fileURL, c.bucket)
	if err != nil || key == "" {
		return nil
	}
	_, err = c.svc.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	return err
}

func extractObjectKey(fileURL, bucket string) (string, error) {
	if !strings.Contains(fileURL, "http") {
		k := strings.TrimPrefix(fileURL, "/")
		if strings.HasPrefix(k, bucket+"/") {
			k = strings.TrimPrefix(k, bucket+"/")
		}
		return k, nil
	}
	parts := strings.SplitN(fileURL, ".cloud/", 2)
	var pathPart string
	if len(parts) > 1 {
		pathPart = parts[1]
	} else {
		u, err := url.Parse(fileURL)
		if err != nil {
			return "", err
		}
		pathPart = strings.TrimPrefix(u.Path, "/")
	}
	// Убираем префикс bucket/ из ключа для API PutObject/DeleteObject.
	if strings.HasPrefix(pathPart, bucket+"/") {
		pathPart = strings.TrimPrefix(pathPart, bucket+"/")
	}
	return pathPart, nil
}
