package middleware

import (
	"strconv"
	"strings"

	"alabapi/database"
	"alabapi/models"
	"alabapi/utils"

	"github.com/gofiber/fiber/v2"
)

func RequireAuth() fiber.Handler {
	return func(c *fiber.Ctx) error {
		authHeader := strings.TrimSpace(c.Get("Authorization"))
		if authHeader == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Missing Authorization header",
			})
		}

		tokenStr := authHeader
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			tokenStr = strings.TrimSpace(authHeader[7:])
		}

		claims, err := utils.ParseJWT(tokenStr)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: " + err.Error(),
			})
		}

		c.Locals("claims", claims)
		c.Locals("user_id", claims.UserID)

		roleID := claims.RoleID
		var liveUser struct {
			RoleID     int  `gorm:"column:role_id"`
			StatusID   int  `gorm:"column:status_id"`
			IsVerified bool `gorm:"column:is_verified"`
		}
		if err := database.Get().
			Table("users").
			Select("role_id, status_id, is_verified").
			Where("user_id = ?", claims.UserID).
			First(&liveUser).Error; err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Unauthorized: account not found",
			})
		}
		if liveUser.StatusID != models.RefAccountActive {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Forbidden: account is inactive or suspended",
			})
		}
		if !liveUser.IsVerified {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Forbidden: account is not verified",
			})
		}
		if liveUser.RoleID > 0 {
			roleID = liveUser.RoleID
		}
		c.Locals("role_id", roleID)
		return c.Next()
	}
}

func RequireRoles(allowedRoles ...int) fiber.Handler {
	return func(c *fiber.Ctx) error {
		roleID, ok := c.Locals("role_id").(int)
		if !ok {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Forbidden: role not found",
			})
		}

		for _, allowed := range allowedRoles {
			if roleID == allowed {
				return c.Next()
			}
		}

		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Forbidden: insufficient role permissions",
		})
	}
}

func RequireModule(moduleID int) fiber.Handler {
	return func(c *fiber.Ctx) error {
		roleID, ok := c.Locals("role_id").(int)
		if !ok {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Forbidden: role not found",
			})
		}

		var access models.RoleAccess
		if err := database.Get().Where("roleid = ?", roleID).First(&access).Error; err != nil {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Forbidden: no role access configured",
			})
		}

		target := strconv.Itoa(moduleID)
		for _, id := range strings.Split(access.ModuleIDs, ",") {
			if strings.TrimSpace(id) == target {
				return c.Next()
			}
		}

		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Forbidden: you do not have access to this module",
		})
	}
}

func GetClaims(c *fiber.Ctx) *utils.JWTClaims {
	if claims, ok := c.Locals("claims").(*utils.JWTClaims); ok {
		return claims
	}
	return nil
}
