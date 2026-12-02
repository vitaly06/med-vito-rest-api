package httpserver

import (
	"io"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"

	authmw "med-vito/api-go/internal/httpserver/middleware"
	"med-vito/api-go/internal/service"
)

// RegisterUserRoutes — пути как Nest UserController.
// Статические сегменты (update-settings, verify-email, …) объявлены выше :id, чтобы Fiber не принял их за id.
func RegisterUserRoutes(app fiber.Router, u *service.UserService, auth *service.AuthService) {
	g := app.Group("/user")
	sess := authmw.RequireSession(auth)
	mod := authmw.RequireModerator(auth)
	adm := authmw.RequireAdmin(auth)

	// Список юзеров только для admin (в Nest был открыт — у нас закрыто осознанно).
	g.Get("/find-all", mod, func(c *fiber.Ctx) error {
		out, err := u.FindAllAdmin(c.UserContext())
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	opt := authmw.OptionalSession(auth)

	g.Get("/info/:id", opt, func(c *fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный id"})
		}
		out, err := u.GetUserInfo(c.UserContext(), int32(id))
		if err != nil {
			return writeAppError(c, err)
		}
		if authmw.UserFromLocals(c) == nil {
			out["phoneNumber"] = ""
		}
		return c.JSON(out)
	})

	g.Get("/remaining-free-ads", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		out, err := u.GetRemainingFreeAds(c.UserContext(), me.ID)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Get("/show-number/:userId", sess, func(c *fiber.Ctx) error {
		sellerID, err := strconv.ParseInt(c.Params("userId"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный userId"})
		}
		me := authmw.UserFromLocals(c)
		out, err := u.GetPhoneNumber(c.UserContext(), int32(sellerID), me.ID)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Patch("/update-settings", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		fullName := c.FormValue("fullName")
		phone := c.FormValue("phoneNumber")
		email := c.FormValue("email")
		isAns := c.FormValue("isAnswersCall")
		isHidePhone := c.FormValue("isHidePhone")
		prof := c.FormValue("profileType")
		var photoData []byte
		var photoName, photoCT string
		fh, err := c.FormFile("photo")
		if err == nil && fh != nil {
			photoName = fh.Filename
			photoCT = fh.Header.Get("Content-Type")
			f, err := fh.Open()
			if err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Не удалось прочитать файл"})
			}
			photoData, err = io.ReadAll(f)
			_ = f.Close()
			if err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Не удалось прочитать файл"})
			}
		}
		out, err := u.UpdateSettingsMultipart(c.UserContext(), me.ID, fullName, phone, email, isAns, isHidePhone, prof, photoName, photoCT, photoData)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/verify-email", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		out, err := u.VerifyEmail(c.UserContext(), me.ID)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/verify-code", func(c *fiber.Ctx) error {
		code := strings.TrimSpace(c.Query("code"))
		if code == "" {
			var body struct {
				Code string `json:"code"`
			}
			_ = c.BodyParser(&body)
			code = strings.TrimSpace(body.Code)
		}
		out, err := u.VerifyEmailCode(c.UserContext(), code)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/request-phone-change", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		var body struct {
			Phone string `json:"phone"`
		}
		if err := c.BodyParser(&body); err != nil || strings.TrimSpace(body.Phone) == "" {
			body.Phone = c.FormValue("phone")
		}
		out, err := u.RequestPhoneChange(c.UserContext(), me.ID, body.Phone)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/confirm-phone-change", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		var body struct {
			Code string `json:"code"`
		}
		if err := c.BodyParser(&body); err != nil || strings.TrimSpace(body.Code) == "" {
			body.Code = c.FormValue("code")
		}
		out, err := u.ConfirmPhoneChange(c.UserContext(), me.ID, body.Code)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/request-email-change", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		var body struct {
			Email string `json:"email"`
		}
		if err := c.BodyParser(&body); err != nil || strings.TrimSpace(body.Email) == "" {
			body.Email = c.FormValue("email")
		}
		out, err := u.RequestEmailChange(c.UserContext(), me.ID, body.Email)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Post("/confirm-email-change", sess, func(c *fiber.Ctx) error {
		me := authmw.UserFromLocals(c)
		var body struct {
			Code string `json:"code"`
		}
		if err := c.BodyParser(&body); err != nil || strings.TrimSpace(body.Code) == "" {
			body.Code = c.FormValue("code")
		}
		out, err := u.ConfirmEmailChange(c.UserContext(), me.ID, body.Code)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Put("/set-balance/:userId", mod, func(c *fiber.Ctx) error {
		uid, err := strconv.ParseInt(c.Params("userId"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный userId"})
		}
		bal := c.Query("balance")
		out, err := u.SetBalance(c.UserContext(), int32(uid), bal)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Put("/toggle-banned/:id", mod, func(c *fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный id"})
		}
		out, err := u.ToggleBanned(c.UserContext(), int32(id))
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Patch("/:id", adm, func(c *fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный id"})
		}
		var body struct {
			FullName     *string  `json:"fullName"`
			Email        *string  `json:"email"`
			PhoneNumber  *string  `json:"phoneNumber"`
			ProfileType  *string  `json:"profileType"`
			BonusBalance *float64 `json:"bonusBalance"`
		}
		if err := c.BodyParser(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректное тело"})
		}
		out, err := u.AdminUpdateUser(c.UserContext(), int32(id), body.FullName, body.Email, body.PhoneNumber, body.ProfileType, body.BonusBalance)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Put("/:id/role", adm, func(c *fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный id"})
		}
		var body struct {
			Role string `json:"role"`
		}
		if err := c.BodyParser(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректное тело"})
		}
		out, err := u.AdminSetUserRole(c.UserContext(), int32(id), body.Role)
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})

	g.Delete("/:id", adm, func(c *fiber.Ctx) error {
		id, err := strconv.ParseInt(c.Params("id"), 10, 32)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"statusCode": 400, "message": "Некорректный id"})
		}
		out, err := u.DeleteUser(c.UserContext(), int32(id))
		if err != nil {
			return writeAppError(c, err)
		}
		return c.JSON(out)
	})
}
