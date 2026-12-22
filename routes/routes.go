package routes

import (
	"time"

	"alabapi/handlers"
	"alabapi/middleware"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
)

const AppVersion = "1.0.0"

func healthHandler(c *fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"message": "Welcome to ALAB FC API",
		"version": AppVersion,
	})
}

func newRateLimiter(max int, window time.Duration, msg string) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        max,
		Expiration: window,
		KeyGenerator: func(c *fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"error": msg,
			})
		},
	})
}

func SetupRoutes(app *fiber.App) {
	app.Get("/", healthHandler)
	app.Get("/health", healthHandler)

	globalAPILimiter := newRateLimiter(180, time.Minute, "Too many requests. Please slow down and try again shortly.")
	authLoginLimiter := newRateLimiter(10, time.Minute, "Too many authentication attempts. Please wait 1 minute and try again.")
	authSignupLimiter := newRateLimiter(5, time.Minute, "Too many registration or email verification requests. Please wait 1 minute and try again.")

	api := app.Group("/api", globalAPILimiter, handlers.SheetsRealtimeSyncMiddleware())
	api.Get("/health", healthHandler)

	api.Get("/references", handlers.GetReferences)
	api.Get("/references/parent/:parent_id", handlers.GetReferencesByParent)
	api.Post("/references", middleware.RequireAuth(), middleware.RequireModule(28), handlers.CreateReference)
	api.Put("/references/:seqnum", middleware.RequireAuth(), middleware.RequireModule(28), handlers.UpdateReference)
	api.Delete("/references/:seqnum", middleware.RequireAuth(), middleware.RequireModule(28), handlers.DeleteReference)

	api.Post("/auth/register", authSignupLimiter, handlers.Register)
	api.Post("/auth/register-admin", authSignupLimiter, handlers.RegisterAdmin)
	api.Get("/auth/verify-email", handlers.VerifyEmailLink)
	api.Get("/auth/registration-status", handlers.GetRegistrationStatus)
	api.Post("/auth/resend-verification", authSignupLimiter, handlers.ResendVerificationEmail)
	api.Post("/auth/verify-otp", authLoginLimiter, handlers.VerifyAuthenticator)
	api.Post("/auth/login", authLoginLimiter, handlers.Login)
	api.Post("/auth/forgot-password", authLoginLimiter, handlers.ForgotPassword)
	api.Get("/auth/me", middleware.RequireAuth(), handlers.GetMe)
	api.Put("/profile", middleware.RequireAuth(), handlers.UpdateOwnProfile)
	api.Put("/auth/profile", middleware.RequireAuth(), handlers.UpdateOwnProfile)
	api.Put("/users/profile", middleware.RequireAuth(), handlers.UpdateOwnProfile)

	api.Get("/dashboard", middleware.RequireAuth(), middleware.RequireModule(1), handlers.GetDashboard)

	api.Get("/rbac/my-access", middleware.RequireAuth(), handlers.GetMyAccess)
	api.Get("/rbac/modules", middleware.RequireAuth(), handlers.GetModules)
	api.Get("/rbac/role-access", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), handlers.GetRoleAccessList)
	api.Get("/rbac/role-access/:role_id", middleware.RequireAuth(), handlers.GetRoleAccessByRole)
	api.Put("/rbac/role-access/:role_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(29), handlers.UpdateRoleAccess)
	api.Patch("/rbac/role-access/:role_id/toggle", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(29), handlers.ToggleRoleModule)
	api.Delete("/rbac/role-access/:role_id/module/:module_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(29), handlers.RemoveRoleModule)

	api.Get("/players", middleware.RequireAuth(), handlers.GetPlayers)
	api.Post("/players", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(23), handlers.CreatePlayer)
	api.Put("/players/:id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(23), handlers.UpdatePlayer)
	api.Delete("/players/:id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(23), handlers.DeletePlayer)

	api.Get("/sessions", middleware.RequireAuth(), middleware.RequireModule(10), handlers.GetTrainingSessions)
	api.Post("/sessions", middleware.RequireAuth(), middleware.RequireModule(11), handlers.CreateTrainingSession)
	api.Put("/sessions/:id", middleware.RequireAuth(), middleware.RequireModule(12), handlers.UpdateTrainingSession)
	api.Delete("/sessions/:id", middleware.RequireAuth(), middleware.RequireModule(12), handlers.DeleteTrainingSession)
	api.Get("/sessions/:id/attendance", middleware.RequireAuth(), middleware.RequireModule(13), handlers.GetSessionAttendance)

	api.Get("/attendance/daily", middleware.RequireAuth(), middleware.RequireModule(13), handlers.GetDailyAttendance)
	api.Post("/attendance/daily", middleware.RequireAuth(), middleware.RequireModule(14), handlers.RecordDailyAttendance)
	api.Get("/attendance/history", middleware.RequireAuth(), middleware.RequireModule(13), handlers.GetAllPlayersAttendanceHistory)
	api.Get("/attendance/player/:player_id", middleware.RequireAuth(), middleware.RequireModule(13), handlers.GetPlayerAttendanceHistory)
	api.Post("/attendance", middleware.RequireAuth(), middleware.RequireModule(14), handlers.RecordAttendance)
	api.Post("/attendance/bulk", middleware.RequireAuth(), middleware.RequireModule(14), handlers.RecordBulkAttendance)

	api.Get("/attendance/coaches/daily", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin, models.RefRoleCoach), handlers.GetDailyCoachAttendance)
	api.Post("/attendance/coaches/daily", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin, models.RefRoleCoach), handlers.RecordDailyCoachAttendance)
	api.Get("/attendance/coaches/history", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin, models.RefRoleCoach), handlers.GetAllCoachesAttendanceHistory)
	api.Get("/attendance/coaches/:coach_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin, models.RefRoleCoach), handlers.GetCoachAttendanceHistory)

	api.Get("/users", middleware.RequireAuth(), middleware.RequireModule(26), handlers.GetUsers)
	api.Get("/users/:id", middleware.RequireAuth(), handlers.GetUserByID)
	api.Put("/users/:id/profile", middleware.RequireAuth(), handlers.UpdateUserProfile)
	api.Put("/users/:id/role", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(27), handlers.UpdateUserRole)

	api.Get("/my-players", middleware.RequireAuth(), handlers.GetMyPlayers)
	api.Get("/parents", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin, models.RefRoleCoach), handlers.GetParents)
	api.Get("/parents/:parent_id/players", middleware.RequireAuth(), handlers.GetParentPlayers)
	api.Post("/parents/link-player", middleware.RequireAuth(), middleware.RequireModule(24), handlers.LinkParentPlayer)
	api.Delete("/parents/link-player/:id", middleware.RequireAuth(), middleware.RequireModule(24), handlers.UnlinkParentPlayer)

	api.Get("/soa", middleware.RequireAuth(), middleware.RequireModule(16), handlers.GetSOAs)
	api.Get("/soa/fees", middleware.RequireAuth(), middleware.RequireModule(16), handlers.GetSOAFees)
	api.Post("/soa/fees", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.CreateSOAFee)
	api.Put("/soa/fees/:fee_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.UpdateSOAFee)
	api.Delete("/soa/fees/:fee_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.DeleteSOAFee)
	api.Get("/soa/auto-generate/preview", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.PreviewAutoGenerateSOA)
	api.Post("/soa/auto-generate", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.AutoGenerateSOAs)
	api.Post("/soa/send-emails", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.SendBulkSOAEmails)
	api.Post("/soa/send-overdue-reminders", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.SendOverdueSOAReminders)
	api.Post("/cron/overdue-soa-reminders", handlers.CronOverdueSOAReminders)
	api.Get("/soa/player/:player_id", middleware.RequireAuth(), middleware.RequireModule(16), handlers.GetPlayerSOAs)
	api.Get("/soa/:id", middleware.RequireAuth(), middleware.RequireModule(16), handlers.GetSOAByID)
	api.Post("/soa", middleware.RequireAuth(), middleware.RequireModule(17), handlers.CreateSOA)
	api.Post("/soa/:id/items", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.AddSOAItem)
	api.Post("/soa/:id/send-email", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(17), handlers.SendSOAEmail)
	api.Put("/soa/:id", middleware.RequireAuth(), middleware.RequireModule(17), handlers.UpdateSOA)
	api.Delete("/soa/:id", middleware.RequireAuth(), middleware.RequireModule(18), handlers.DeleteSOA)
	api.Post("/soa/:id/pay", middleware.RequireAuth(), middleware.RequireModule(19), handlers.SubmitSOAPayment)
	api.Patch("/soa/payments/:payment_id/verify", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(20), handlers.VerifySOAPayment)
	api.Delete("/soa/payments/:payment_id", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), middleware.RequireModule(20), handlers.RejectSOAPayment)

	api.Get("/tournaments", handlers.GetTournaments)
	api.Post("/tournaments", middleware.RequireAuth(), middleware.RequireModule(4), handlers.CreateTournament)
	api.Put("/tournaments/matches/:match_id", middleware.RequireAuth(), middleware.RequireModule(5), handlers.UpdateTournamentMatch)
	api.Delete("/tournaments/matches/:match_id", middleware.RequireAuth(), middleware.RequireModule(5), handlers.DeleteTournamentMatch)
	api.Get("/tournaments/roster/email-consent", handlers.HandleEmailRosterConsent)
	api.Patch("/tournaments/roster/:roster_id/consent", middleware.RequireAuth(), middleware.RequireModule(8), handlers.UpdateParentConsent)
	api.Delete("/tournaments/roster/:roster_id", middleware.RequireAuth(), middleware.RequireModule(7), handlers.RemoveTournamentRoster)
	api.Get("/tournaments/:id", handlers.GetTournamentByID)
	api.Put("/tournaments/:id", middleware.RequireAuth(), middleware.RequireModule(5), handlers.UpdateTournament)
	api.Delete("/tournaments/:id", middleware.RequireAuth(), middleware.RequireModule(6), handlers.DeleteTournament)
	api.Get("/tournaments/:id/matches", handlers.GetTournamentMatches)
	api.Post("/tournaments/:id/matches", middleware.RequireAuth(), middleware.RequireModule(4), handlers.AddTournamentMatches)
	api.Post("/tournaments/:id/notify", middleware.RequireAuth(), middleware.RequireModule(4), handlers.NotifyTournamentParents)
	api.Get("/tournaments/:id/roster", middleware.RequireAuth(), handlers.GetTournamentRoster)
	api.Post("/tournaments/:id/roster", middleware.RequireAuth(), middleware.RequireModule(7), handlers.AddTournamentRoster)

	api.Get("/sheets/status", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), handlers.GetSheetsSyncStatus)
	api.Post("/sheets/sync", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), handlers.SyncAllToGoogleSheets)

	api.Get("/audit-logs", middleware.RequireAuth(), middleware.RequireRoles(models.RefRoleAdmin), handlers.GetAuditLogs)
}
