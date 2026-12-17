package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	mailpkg "med-vito/api-go/internal/pkg/mail"
	"med-vito/api-go/internal/repository"
)

func (s *ProductService) sendProductEmail(to, subject, html string) {
	if strings.TrimSpace(s.cfg.SMTPHost) == "" || strings.TrimSpace(to) == "" {
		return
	}
	_ = mailpkg.SendHTMLSmart(s.cfg.SMTPHost, s.cfg.SMTPPort, s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPFrom, to, subject, html, s.cfg.SMTPSecure, s.cfg.SMTPTLSInsecure)
}

func (s *ProductService) DeleteProduct(ctx context.Context, productID, userID int32, isAdmin bool) (map[string]any, error) {
	prodName, uid, _, ownerEmail, err := s.prod.GetProductOwnerInfo(ctx, productID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{400, "Товар для удаления не найден"}
	}
	if err != nil {
		return nil, err
	}
	if !isAdmin && uid != userID {
		return nil, &AppError{403, "Вы не можете удалить чужой товар"}
	}
	_, imgs, _ := s.prod.GetProductOwnerAndImages(ctx, productID)
	if s.s3 != nil {
		for _, u := range imgs {
			_ = s.s3.DeleteByURL(ctx, u)
		}
	}
	if err := s.prod.DeleteProductByID(ctx, productID); err != nil {
		return nil, err
	}
	// Уведомление при удалении товара
	if s.support != nil && uid > 0 {
		if isAdmin && uid != userID {
			go s.support.NotifyUserBilling(context.Background(), uid, fmt.Sprintf("⚠️ Ваше объявление «%s» (ID %d) было удалено администратором.", prodName, productID))
		} else {
			go s.support.NotifyUserBilling(context.Background(), uid, fmt.Sprintf("🗑️ Ваше объявление «%s» (ID %d) удалено.", prodName, productID))
		}
	}
	if isAdmin && uid != userID && ownerEmail != "" {
		go s.sendProductEmail(ownerEmail, fmt.Sprintf("Объявление «%s» удалено", prodName), fmt.Sprintf("<p>Ваше объявление «%s» (ID %d) удалено администратором.</p>", prodName, productID))
	}
	return map[string]any{"message": "Товар успешно удалён"}, nil
}

// UpdateImagesOptions управляет сохранением/удалением существующих фото при PATCH товара.
type UpdateImagesOptions struct {
	Existing     []string
	HasExisting  bool
	MainNewFirst bool
}

func filterKeptExistingImages(dbImages, requested []string, baseURL string) []string {
	allowed := make(map[string]string, len(dbImages))
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	for _, raw := range dbImages {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		allowed[t] = raw
		if trimmedBase != "" && strings.HasPrefix(t, "/") {
			allowed[trimmedBase+t] = raw
		}
	}
	kept := make([]string, 0, len(requested))
	for _, req := range requested {
		t := strings.TrimSpace(req)
		if t == "" {
			continue
		}
		if orig, ok := allowed[t]; ok {
			kept = append(kept, orig)
		}
	}
	return kept
}

func (s *ProductService) UpdateProduct(ctx context.Context, productID, userID int32, name, priceStr, quantityStr, state, description, address, categoryStr, subStr, typeStr, videoStr, fieldJSON string, files []UploadedFile, imgOpts UpdateImagesOptions) (map[string]any, error) {
	if s.s3 == nil && len(files) > 0 {
		return nil, &AppError{500, "S3 не настроен"}
	}
	uid, currentTypeID, existingImages, currentDesc, hasPaidExtraPhotos, hasPaidExtraDesc, modState, err := s.prod.ProductWithTypeForUpdate(ctx, productID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{400, "Товар не найден"}
	}
	if err != nil {
		return nil, err
	}
	if uid != userID {
		return nil, &AppError{403, "Вы не можете редактировать чужой товар"}
	}
	isDraft := modState == "DRAFT"
	fvMap, err := parseFieldValuesMap(fieldJSON)
	if err != nil {
		if !isDraft {
			return nil, &AppError{400, err.Error()}
		}
		fvMap = map[string]string{}
	}
	var fieldIDs []int32
	for k := range fvMap {
		if id64, err := strconv.ParseInt(k, 10, 32); err == nil {
			fieldIDs = append(fieldIDs, int32(id64))
		}
	}
	var categoryIDPtr, subCategoryIDPtr, typeIDPtr *int32
	if strings.TrimSpace(categoryStr) != "" || strings.TrimSpace(subStr) != "" {
		if strings.TrimSpace(categoryStr) == "" || strings.TrimSpace(subStr) == "" {
			return nil, &AppError{400, "Для смены категории укажите и categoryId, и subcategoryId"}
		}
		catID, err := strconv.ParseInt(strings.TrimSpace(categoryStr), 10, 32)
		if err != nil {
			return nil, &AppError{400, "Некорректный categoryId"}
		}
		subID, err := strconv.ParseInt(strings.TrimSpace(subStr), 10, 32)
		if err != nil {
			return nil, &AppError{400, "Некорректный subcategoryId"}
		}
		ok, err := s.prod.SubCategoryBelongsToCategory(ctx, int32(catID), int32(subID))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &AppError{400, "Подкатегория не принадлежит указанной категории"}
		}
		c := int32(catID)
		sc := int32(subID)
		categoryIDPtr = &c
		subCategoryIDPtr = &sc
	}
	if strings.TrimSpace(typeStr) != "" {
		tid, err := strconv.ParseInt(strings.TrimSpace(typeStr), 10, 32)
		if err != nil {
			return nil, &AppError{400, "Некорректный typeId"}
		}
		t := int32(tid)
		typeIDPtr = &t
	}

	effectiveTypeID := currentTypeID
	if typeIDPtr != nil {
		effectiveTypeID = typeIDPtr
	}

	if len(fieldIDs) > 0 && !isDraft {
		if err := s.prod.ValidateTypeFieldIDs(ctx, fieldIDs); err != nil {
			return nil, &AppError{400, err.Error()}
		}
		if effectiveTypeID != nil {
			badNames, err := s.prod.TypeFieldsBelongToType(ctx, *effectiveTypeID, fieldIDs)
			if err != nil {
				return nil, err
			}
			if len(badNames) > 0 {
				return nil, &AppError{400, fmt.Sprintf("Поля %s не принадлежат типу этого товара", strings.Join(badNames, ", "))}
			}
		}
	}

	var namePtr, statePtr, descPtr, addrPtr, vidPtr *string
	var quantityPtr *int32
	var pricePtr *int32
	if strings.TrimSpace(name) != "" {
		if err := validateProductNameLength(name); err != nil {
			return nil, err
		}
		v := strings.TrimSpace(name)
		namePtr = &v
	}
	if strings.TrimSpace(priceStr) != "" {
		p64, err := strconv.ParseInt(strings.TrimSpace(priceStr), 10, 64)
		if err != nil || p64 < 1 || p64 > 1_000_000_000 {
			if !isDraft {
				return nil, &AppError{400, "Цена должна быть от 1 до 1 000 000 000 ₽"}
			}
		} else {
			pp := int32(p64)
			pricePtr = &pp
		}
	}
	if strings.TrimSpace(state) != "" {
		if isDraft {
			v := strings.TrimSpace(strings.ToUpper(state))
			if v == "NEW" || v == "USED" {
				statePtr = &v
			}
		} else {
			v := strings.TrimSpace(state)
			statePtr = &v
		}
	}
	if strings.TrimSpace(quantityStr) != "" {
		q, err := strconv.Atoi(strings.TrimSpace(quantityStr))
		if err != nil || q < 1 {
			if !isDraft {
				return nil, &AppError{400, "Количество должно быть целым числом больше 0"}
			}
		} else {
			qq := int32(q)
			quantityPtr = &qq
		}
	}
	if description != "" {
		descPtr = &description
	}
	if strings.TrimSpace(address) != "" {
		v := strings.TrimSpace(address)
		addrPtr = &v
	}
	if videoStr != "" {
		v := strings.TrimSpace(videoStr)
		vidPtr = &v
	}

	keptExisting := existingImages
	if imgOpts.HasExisting {
		keptExisting = filterKeptExistingImages(existingImages, imgOpts.Existing, s.cfg.BaseURL)
	}

	totalImagesCount := len(keptExisting) + len(files)
	effectiveDesc := description
	if descPtr == nil {
		effectiveDesc = currentDesc
	}

	if totalImagesCount > paidMaxImages {
		return nil, &AppError{400, "Можно загрузить не более 15 фото"}
	}
	if len([]rune(strings.TrimSpace(effectiveDesc))) > paidDescMaxLen {
		return nil, &AppError{400, "Описание не должно превышать 7000 символов"}
	}

	extraCost := 0
	setPaidExtraPhotos := false
	setPaidExtraDesc := false
	if !isDraft {
		alreadyHasExtraPhotos := hasPaidExtraPhotos || len(existingImages) > freeMaxImages
		if totalImagesCount > freeMaxImages && !alreadyHasExtraPhotos {
			extraCost += repository.AdListingCost
			setPaidExtraPhotos = true
		} else if len(existingImages) > freeMaxImages && !hasPaidExtraPhotos {
			setPaidExtraPhotos = true
		}

		alreadyHasExtraDesc := hasPaidExtraDesc || len([]rune(strings.TrimSpace(currentDesc))) > freeDescMaxLen
		if len([]rune(strings.TrimSpace(effectiveDesc))) > freeDescMaxLen && !alreadyHasExtraDesc {
			extraCost += repository.AdListingCost
			setPaidExtraDesc = true
		} else if len([]rune(strings.TrimSpace(currentDesc))) > freeDescMaxLen && !hasPaidExtraDesc {
			setPaidExtraDesc = true
		}
	}

	var newImages []string
	for _, f := range files {
		u, err := s.s3.Upload(ctx, "products", f.Name, f.ContentType, f.Body)
		if err != nil {
			return nil, &AppError{400, "Ошибка загрузки в S3: " + err.Error()}
		}
		newImages = append(newImages, u)
	}
	var imgsArg []string
	if imgOpts.HasExisting || len(newImages) > 0 {
		imgsArg = make([]string, 0, len(keptExisting)+len(newImages))
		if imgOpts.MainNewFirst && len(newImages) > 0 {
			imgsArg = append(imgsArg, newImages[0])
			imgsArg = append(imgsArg, keptExisting...)
			imgsArg = append(imgsArg, newImages[1:]...)
		} else {
			imgsArg = append(imgsArg, keptExisting...)
			imgsArg = append(imgsArg, newImages...)
		}
	}

	if err := s.prod.UpdateProductTx(ctx, productID, userID, namePtr, pricePtr, quantityPtr, statePtr, descPtr, addrPtr, categoryIDPtr, subCategoryIDPtr, typeIDPtr, vidPtr, imgsArg, setPaidExtraPhotos, setPaidExtraDesc, extraCost); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{400, "Товар не найден"}
		}
		if errors.Is(err, repository.ErrInsufficientFunds) {
			return nil, &AppError{400, fmt.Sprintf("Недостаточно средств на балансе. Для сохранения изменений требуется %d ₽", extraCost)}
		}
		return nil, &AppError{400, "Ошибка при обновлении: " + err.Error()}
	}
	if effectiveTypeID != nil {
		if err := s.prod.DeleteMismatchedProductFieldValues(ctx, productID, *effectiveTypeID); err != nil {
			return nil, err
		}
	}
	var allowedDraftFields map[int32]struct{}
	if isDraft && effectiveTypeID != nil && len(fieldIDs) > 0 {
		if allowed, err := s.prod.FilterTypeFieldIDsByType(ctx, *effectiveTypeID, fieldIDs); err == nil {
			allowedDraftFields = allowed
		}
	}
	for k, v := range fvMap {
		fid64, err := strconv.ParseInt(k, 10, 32)
		if err != nil {
			continue
		}
		fid := int32(fid64)
		if allowedDraftFields != nil {
			if _, ok := allowedDraftFields[fid]; !ok {
				continue
			}
		}
		if err := s.prod.UpsertProductFieldValue(ctx, productID, fid, v); err != nil {
			return nil, err
		}
	}
	prod, err := s.prod.LoadProductWithRelations(ctx, productID)
	if err != nil {
		return nil, err
	}
	if s.support != nil && (namePtr != nil || descPtr != nil || addrPtr != nil || imgsArg != nil) {
		pName, _ := prod["name"].(string)
		if pName == "" {
			pName = fmt.Sprintf("#%d", productID)
		}
		go s.support.NotifyUserBilling(context.Background(), userID, fmt.Sprintf("🕒 Ваш товар «%s» обновлён и отправлен на повторную модерацию.", pName))
	}
	return map[string]any{"message": "Товар успешно обновлён и отправлен на повторную модерацию", "product": prod}, nil
}

func (s *ProductService) AvailableFilters(ctx context.Context, catSlug, subSlug, typeSlug *string) (map[string]any, error) {
	return s.prod.BuildAvailableFilters(ctx, catSlug, subSlug, typeSlug)
}

// ProductSearchQuery — query-параметры поиска.
type ProductSearchQuery struct {
	Search, CategorySlug, SubCategorySlug, TypeSlug *string
	MinPrice, MaxPrice                              *int32
	MinRating, MaxRating                            *float64
	State, Region, ProfileType                      *string
	HasSecureDeal                                   *bool
	FieldValuesJSON                                 *string
	SortBy                                          string
	Page, Limit                                     int
}

func (s *ProductService) FindAll(ctx context.Context, viewer *int32, q ProductSearchQuery, useSearch bool) ([]map[string]any, error) {
	if !useSearch {
		rows, err := s.prod.ListProductsPublic(ctx, `CASE
			WHEN COALESCE((
				SELECT MAX(pr."pricePerDay") FROM "ProductPromotion" pp
				JOIN "Promotion" pr ON pr.id = pp."promotionId"
				WHERE pp."productId" = p.id AND pp."isActive" AND pp."isPaid" AND pp."endDate" >= NOW()
			), 0) >= 100 THEN 1
			WHEN COALESCE((
				SELECT MAX(pr."pricePerDay") FROM "ProductPromotion" pp
				JOIN "Promotion" pr ON pr.id = pp."promotionId"
				WHERE pp."productId" = p.id AND pp."isActive" AND pp."isPaid" AND pp."endDate" >= NOW()
			), 0) > 0 THEN 2
			ELSE 3
		END ASC, p."createdAt" DESC`, 0, 0)
		if err != nil {
			return nil, err
		}
		if s.stat != nil {
			var uid *int32
			if viewer != nil {
				uid = viewer
			}
			s.stat.TrackSearch(ctx, uid, q.Search, q.Region, q.CategorySlug, q.SubCategorySlug, q.TypeSlug, len(rows))
		}
		return s.mapListWithFavorites(ctx, rows, viewer)
	}

	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Page <= 0 {
		q.Page = 1
	}

	sp := repository.ProductSearchParams{SortBy: q.SortBy, Page: q.Page, Limit: q.Limit}
	if q.Search != nil {
		sp.Search = q.Search
	}
	if q.CategorySlug != nil && *q.CategorySlug != "" {
		id, err := s.prod.CategoryIDBySlug(ctx, *q.CategorySlug)
		if err != nil {
			return nil, err
		}
		sp.CategoryID = id
	}
	if q.SubCategorySlug != nil && *q.SubCategorySlug != "" {
		id, err := s.prod.SubCategoryIDBySlug(ctx, *q.SubCategorySlug)
		if err != nil {
			return nil, err
		}
		sp.SubCategoryID = id
	}
	if q.TypeSlug != nil && *q.TypeSlug != "" {
		id, err := s.prod.TypeIDBySlug(ctx, *q.TypeSlug)
		if err != nil {
			return nil, err
		}
		sp.TypeID = id
	}
	sp.MinPrice, sp.MaxPrice = q.MinPrice, q.MaxPrice
	sp.MinRating, sp.MaxRating = q.MinRating, q.MaxRating
	sp.State, sp.Region, sp.ProfileType = q.State, q.Region, q.ProfileType
	sp.HasSecureDeal = q.HasSecureDeal
	if q.FieldValuesJSON != nil && strings.TrimSpace(*q.FieldValuesJSON) != "" {
		m, err := parseFieldValuesMap(*q.FieldValuesJSON)
		if err != nil {
			return nil, &AppError{400, err.Error()}
		}
		sp.FieldValues = m
	}
	rows, err := s.prod.SearchProducts(ctx, sp)
	if err != nil {
		return nil, err
	}
	rows = enforcePaidSlots(rows, q.Page, q.Limit)
	if s.stat != nil {
		var uid *int32
		if viewer != nil {
			uid = viewer
		}
		s.stat.TrackSearch(ctx, uid, q.Search, q.Region, q.CategorySlug, q.SubCategorySlug, q.TypeSlug, len(rows))
	}
	return s.mapListWithFavorites(ctx, rows, viewer)
}

func (s *ProductService) RandomProducts(ctx context.Context, viewer *int32) ([]map[string]any, error) {
	rows, err := s.prod.RandomSubcategoriesWithProducts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		var fav bool
		if viewer != nil {
			fav, err = s.prod.IsFavorite(ctx, *viewer, pr.ID)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, s.formatListItem(pr, fav, false, 0))
	}
	return out, nil
}

func (s *ProductService) RecommendedBySubcategory(ctx context.Context, viewer *int32, subcategoryID int32, limit int) ([]map[string]any, error) {
	rows, err := s.prod.RecommendedBySubcategory(ctx, subcategoryID, limit)
	if err != nil {
		return nil, err
	}
	paidInTop := 0
	for i := 0; i < len(rows) && i < 6; i++ {
		if rows[i].PromotionLevel > 0 {
			paidInTop++
			if paidInTop > 2 {
				for j := i + 1; j < len(rows); j++ {
					if rows[j].PromotionLevel == 0 {
						rows[i], rows[j] = rows[j], rows[i]
						break
					}
				}
			}
		}
	}
	return s.mapListWithFavorites(ctx, rows, viewer)
}

func (s *ProductService) ProductsByUserID(ctx context.Context, viewer *int32, userID int32, activeOnly bool) ([]map[string]any, error) {
	ok, err := s.prod.UserExists(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AppError{400, "Пользователь не найден"}
	}
	rows, err := s.prod.ListProductsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		isOwner := viewer != nil && *viewer == userID
		if activeOnly || !isOwner {
			if pr.ModerateState == nil || *pr.ModerateState != "APPROVED" || pr.IsHide {
				continue
			}
		} else if pr.ModerateState != nil && *pr.ModerateState == "DRAFT" {
			continue
		}
		var fav bool
		if viewer != nil {
			fav, _ = s.prod.IsFavorite(ctx, *viewer, pr.ID)
		}
		hasPromo := pr.PromotionLevel > 0
		item := s.formatListItem(pr, fav, hasPromo, pr.PromotionLevel)
		if isOwner && (pr.ModerateState == nil || *pr.ModerateState != "DRAFT") {
			appendProductLifetime(item, pr.CreatedAt, pr.ExpiresAt)
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *ProductService) MyDrafts(ctx context.Context, userID int32) ([]map[string]any, error) {
	rows, err := s.prod.ListDraftProductsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		out = append(out, s.formatListItem(pr, false, pr.PromotionLevel > 0, pr.PromotionLevel))
	}
	return out, nil
}

func (s *ProductService) PublishDraft(ctx context.Context, productID, userID int32) (map[string]any, error) {
	card, err := s.prod.GetProductCard(ctx, productID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{404, "Черновик не найден"}
	}
	if err != nil {
		return nil, err
	}
	if card.UserID != userID {
		return nil, &AppError{403, "Нет доступа к этому объявлению"}
	}
	if card.ModerateState != "DRAFT" {
		return nil, &AppError{400, "Это не черновик"}
	}
	name := strings.TrimSpace(card.Name)
	if name == "" || name == "Черновик" {
		return nil, &AppError{400, "Укажите название объявления"}
	}
	addr := strings.TrimSpace(card.Address)
	if addr == "" || addr == "—" {
		return nil, &AppError{400, "Укажите адрес"}
	}
	if card.Price < 1 {
		return nil, &AppError{400, "Укажите цену"}
	}
	st := strings.TrimSpace(strings.ToUpper(card.State))
	if st != "NEW" && st != "USED" {
		return nil, &AppError{400, "Укажите состояние товара (NEW или USED)"}
	}

	if err := s.prod.PublishDraftTx(ctx, productID, userID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{404, "Черновик не найден"}
		}
		if errors.Is(err, repository.ErrInsufficientFunds) {
			return nil, &AppError{400, fmt.Sprintf("Недостаточно средств для публикации. Требуется %d ₽.", repository.AdListingCost)}
		}
		return nil, err
	}
	prod, err := s.prod.LoadProductWithRelations(ctx, productID)
	if err != nil {
		return nil, err
	}
	if s.support != nil {
		go s.support.NotifyUserBilling(context.Background(), userID, fmt.Sprintf("🕒 Ваш товар «%s» опубликован и отправлен на модерацию. Мы уведомим вас о результате.", card.Name))
	}
	return map[string]any{
		"message":       "Черновик опубликован и отправлен на модерацию",
		"product":       prod,
		"isDraft":       false,
		"moderateState": "MODERATE",
	}, nil
}

func (s *ProductService) AddFavorite(ctx context.Context, userID, productID int32) (map[string]any, error) {
	ok, err := s.prod.ProductExists(ctx, productID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AppError{400, "Товар не найден"}
	}
	exists, err := s.prod.IsFavorite(ctx, userID, productID)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, &AppError{400, "Товар уже добавлен в избранное"}
	}
	if err := s.prod.AddFavorite(ctx, userID, productID); err != nil {
		return nil, err
	}
	s.prod.InsertFavoriteAction(ctx, userID, productID)
	return map[string]any{"message": "Товар успешно добавлен в избранное"}, nil
}
func (s *ProductService) RemoveFavorite(ctx context.Context, userID, productID int32) (map[string]any, error) {
	ok, err := s.prod.ProductExists(ctx, productID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AppError{400, "Товар не найден"}
	}
	if err := s.prod.RemoveFavorite(ctx, userID, productID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{400, "Товар не в избранном"}
		}
		return nil, err
	}
	return map[string]any{"message": "Товар успешно удалён из избранного"}, nil
}

func (s *ProductService) MyFavorites(ctx context.Context, userID int32) ([]map[string]any, error) {
	rows, err := s.prod.ListFavoriteProducts(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		out = append(out, s.formatListItem(pr, true, pr.PromotionLevel > 0, pr.PromotionLevel))
	}
	return out, nil
}

func (s *ProductService) GetProductCard(ctx context.Context, productID int32, viewer *int32) (map[string]any, error) {
	card, err := s.prod.GetProductCard(ctx, productID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{400, "Товар не найден"}
	}
	if err != nil {
		return nil, err
	}
	if card.ModerateState == "DRAFT" && (viewer == nil || *viewer != card.UserID) {
		return nil, &AppError{404, "Товар не найден"}
	}
	if viewer != nil && *viewer != card.UserID {
		s.prod.UpsertProductView(ctx, *viewer, productID)
	}
	fvArr := make([]map[string]any, 0, len(card.FieldPairs))
	for _, p := range card.FieldPairs {
		fvArr = append(fvArr, map[string]any{p.FieldName: p.Value})
	}
	var fav bool
	if viewer != nil {
		fav, _ = s.prod.IsFavorite(ctx, *viewer, productID)
	}
	seller, err := s.user.GetUserInfo(ctx, card.UserID)
	if err != nil {
		return nil, err
	}
	if viewer == nil {
		seller["phoneNumber"] = ""
	}
	hasPromo := card.PromotionLevel > 0
	return map[string]any{
		"id": card.ID, "name": card.Name, "description": card.Description, "price": card.Price, "quantity": card.Quantity,
		"isHide": card.IsHide, "images": card.Images, "address": card.Address, "userId": card.UserID, "videoUrl": card.VideoURL,
		"category":    map[string]any{"id": card.CategoryID, "name": card.CategoryName, "slug": card.CategorySlug},
		"subCategory": map[string]any{"id": card.SubCatID, "name": card.SubCatName, "slug": card.SubCatSlug},
		"type": func() map[string]any {
			if card.TypeID == nil {
				return nil
			}
			return map[string]any{"id": *card.TypeID, "name": card.TypeName, "slug": card.TypeSlug}
		}(),
		"fieldValues":        fvArr,
		"isFavorited":        fav,
		"seller":             seller,
		"hasPromotion":       hasPromo,
		"isPaid":             hasPromo,
		"promotionLevel":     card.PromotionLevel,
		"promotionName":      card.PromotionName,
		"viewsCount":         card.ViewsCount,
		"todayViewsCount":    card.TodayViewsCount,
		"hasPaidExtraPhotos": card.HasPaidExtraPhotos,
		"hasPaidExtraDesc":   card.HasPaidExtraDesc,
		"createdAt":          formatProductDate(card.CreatedAt),
	}, nil
}

// ExtendProduct продлевает активное объявление ещё на 30 дней (за 7 дней до окончания срока и позже).
func (s *ProductService) ExtendProduct(ctx context.Context, productID, userID int32) (map[string]any, error) {
	res, err := s.prod.ExtendProductTx(ctx, productID, userID)
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return nil, &AppError{404, "Товар не найден"}
	case errors.Is(err, repository.ErrForbidden):
		return nil, &AppError{403, "Вы не можете продлить не свой товар"}
	case errors.Is(err, repository.ErrExtendNotAllowed):
		return nil, &AppError{400, fmt.Sprintf("Продлить можно только активное опубликованное объявление за %d дней до окончания срока", repository.ExtendWindowDays)}
	case errors.Is(err, repository.ErrInsufficientFunds):
		return nil, &AppError{400, fmt.Sprintf("Недостаточно средств на балансе. Продление объявления на 30 дней стоит %d ₽. Пополните баланс в профиле.", repository.AdListingCost)}
	case err != nil:
		return nil, err
	}
	out := map[string]any{
		"message": res.Message,
		"renewed": true,
		"paid":    res.Paid,
	}
	if res.ExpiresAt != nil {
		out["expiresAt"] = res.ExpiresAt.Format(time.RFC3339)
	}
	if res.Paid {
		out["cost"] = res.Cost
	}
	return out, nil
}

func (s *ProductService) ToggleProduct(ctx context.Context, productID, userID int32, isAdmin bool) (map[string]any, error) {
	if isAdmin {
		prodName, uid, _, ownerEmail, _ := s.prod.GetProductOwnerInfo(ctx, productID)
		isHide, err := s.prod.ToggleProductHide(ctx, productID)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, &AppError{404, "Товар не найден"}
		}
		if err != nil {
			return nil, err
		}
		msg := "Объявление возвращено в продажу"
		if isHide {
			msg = "Объявление снято с продажи"
			if ownerEmail != "" {
				go s.sendProductEmail(ownerEmail, fmt.Sprintf("Объявление «%s» снято с публикации", prodName), fmt.Sprintf("<p>Ваше объявление «%s» (ID %d) снято с публикации администратором.</p>", prodName, productID))
			}
			if s.support != nil && uid > 0 {
				go s.support.NotifyUserBilling(context.Background(), uid, fmt.Sprintf("Ваше объявление «%s» (ID %d) снято с публикации администратором.", prodName, productID))
			}
		} else {
			if ownerEmail != "" {
				go s.sendProductEmail(ownerEmail, fmt.Sprintf("Объявление «%s» возвращено в публикацию", prodName), fmt.Sprintf("<p>Ваше объявление «%s» (ID %d) возвращено в публикацию администратором.</p>", prodName, productID))
			}
			if s.support != nil && uid > 0 {
				go s.support.NotifyUserBilling(context.Background(), uid, fmt.Sprintf("Ваше объявление «%s» (ID %d) возвращено в публикацию администратором.", prodName, productID))
			}
		}
		return map[string]any{
			"message": msg,
			"isHide":  isHide,
			"renewed": false,
			"paid":    false,
		}, nil
	}

	res, err := s.prod.ToggleProductTx(ctx, productID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{404, "Товар не найден"}
	}
	if errors.Is(err, repository.ErrForbidden) {
		return nil, &AppError{403, "Вы не можете редактировать не свой товар"}
	}
	if errors.Is(err, repository.ErrInsufficientFunds) {
		return nil, &AppError{400, fmt.Sprintf("Недостаточно средств на балансе. Продление объявления на 30 дней стоит %d ₽. Пополните баланс в профиле.", repository.AdListingCost)}
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"message": res.Message,
		"isHide":  res.IsHide,
		"renewed": res.Renewed,
		"paid":    res.Paid,
	}
	if res.ExpiresAt != nil {
		out["expiresAt"] = res.ExpiresAt.Format(time.RFC3339)
	}
	if res.Paid {
		out["cost"] = res.Cost
		out["bonusDeducted"] = res.BonusDeducted
		out["balanceDeducted"] = res.BalanceDeducted
	}
	if s.support != nil && userID > 0 {
		if res.IsHide {
			go s.support.NotifyUserBilling(context.Background(), userID, fmt.Sprintf("📦 Ваше объявление (ID %d) снято с публикации.", productID))
		} else {
			go s.support.NotifyUserBilling(context.Background(), userID, fmt.Sprintf("📦 Ваше объявление (ID %d) возвращено в публикацию.", productID))
		}
	}
	return out, nil
}

func (s *ProductService) ModerateProduct(ctx context.Context, productID int32, status, reason string) error {
	st := strings.TrimSpace(strings.ToUpper(status))
	if st != "APPROVED" && st != "DENIDED" {
		return &AppError{400, "Неверный статус модерации. Доступные статусы: APPROVED, DENIDED"}
	}
	name, sellerID, _, ownerEmail, err := s.prod.GetProductOwnerInfo(ctx, productID)
	if errors.Is(err, repository.ErrNotFound) {
		return &AppError{404, "Товар для модерации не найден"}
	}
	if err != nil {
		return err
	}
	if st == "DENIDED" && strings.TrimSpace(reason) == "" {
		return &AppError{400, "Необходимо указать причину отказа в модерации"}
	}
	var rptr *string
	if st == "DENIDED" {
		r := strings.TrimSpace(reason)
		rptr = &r
	}
	if err := s.prod.SetModerationState(ctx, productID, st, rptr, true); err != nil {
		return err
	}
	if st == "DENIDED" && rptr != nil {
		supportMsg := fmt.Sprintf("❌ Ваш товар «%s» был отклонён модерацией.\n\nПричина: %s\n\nЕсли вы считаете, что произошла ошибка, напишите нам в этот чат.", name, *rptr)
		if s.support != nil {
			go s.support.NotifyUserBilling(context.Background(), sellerID, supportMsg)
		}
		if ownerEmail != "" {
			go s.sendProductEmail(ownerEmail, fmt.Sprintf("Объявление «%s» отклонено модерацией", name), fmt.Sprintf("<p>Ваше объявление «%s» (ID %d) отклонено модерацией.</p><p>Причина: <b>%s</b></p>", name, productID, *rptr))
		}
	} else if st == "APPROVED" {
		if ownerEmail != "" {
			go s.sendProductEmail(ownerEmail, fmt.Sprintf("Объявление «%s» успешно прошло модерацию", name), fmt.Sprintf("<p>Ваше объявление «%s» (ID %d) успешно прошло модерацию и опубликовано на сайте.</p>", name, productID))
		}
		if s.support != nil {
			go s.support.NotifyUserBilling(context.Background(), sellerID, fmt.Sprintf("✅ Ваш товар «%s» успешно прошёл модерацию и опубликован.", name))
		}
	}
	return nil
}

func (s *ProductService) AllProductsToModerate(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.prod.ListProductsModerate(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		out = append(out, s.formatListItem(pr, false, pr.PromotionLevel > 0, pr.PromotionLevel))
	}
	return out, nil
}

func (s *ProductService) AdminProductsByUser(ctx context.Context, userID int32) ([]map[string]any, error) {
	ok, err := s.prod.UserExists(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &AppError{404, "Пользователь не найден"}
	}
	rows, err := s.prod.ListProductsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		item := s.formatListItem(pr, false, pr.PromotionLevel > 0, pr.PromotionLevel)
		modState := "APPROVED"
		if pr.ModerateState != nil && *pr.ModerateState != "" {
			modState = *pr.ModerateState
		}
		item["moderateState"] = modState
		item["statusLabel"] = adminProductStatusLabel(modState, pr.IsHide)
		out = append(out, item)
	}
	return out, nil
}

func adminProductStatusLabel(state string, hidden bool) string {
	switch state {
	case "DRAFT":
		return "Черновик"
	case "MODERATE", "AI_REVIEWED":
		return "На модерации"
	case "DENIDED":
		return "Отклонено"
	case "APPROVED":
		if hidden {
			return "Скрыто"
		}
		return "Активно"
	default:
		return state
	}
}

func (s *ProductService) AllPromotedProducts(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.prod.ListPromotedProducts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, pr := range rows {
		out = append(out, map[string]any{
			"id": pr.ProductID, "name": pr.Name, "price": pr.Price, "images": pr.Images,
			"category": pr.Category, "subCategory": pr.SubCategory, "type": pr.Type, "user": pr.User,
			"createdAt": pr.CreatedAt, "promotions": pr.Promotions,
		})
	}
	return out, nil
}

func (s *ProductService) TogglePromotion(ctx context.Context, promotionID int32) (map[string]any, error) {
	pid, pName, promoName, active, start, end, err := s.prod.TogglePromotionActive(ctx, promotionID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, &AppError{404, "Продвижение не найдено"}
	}
	if err != nil {
		return nil, err
	}
	msg := "отключено"
	if active {
		msg = "включено"
	}
	return map[string]any{
		"message": fmt.Sprintf("Продвижение %s", msg),
		"promotion": map[string]any{
			"id": promotionID, "productId": pid, "productName": pName, "promotionType": promoName,
			"isActive": active, "startDate": start, "endDate": end,
		},
	}, nil
}
