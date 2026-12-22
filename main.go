package main

import (
	"log"
	"os"
	"strings"
	"time"

	"alabapi/database"
	"alabapi/handlers"
	"alabapi/routes"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/helmet"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/joho/godotenv"
)

func buildCORSOriginChecker() func(origin string) bool {
	raw := strings.Trim(strings.TrimSpace(os.Getenv("ALLOWED_ORIGINS")), "'\"")
	allowedSet := make(map[string]bool)
	allowAll := false

	if raw != "" {
		for _, part := range strings.Split(raw, ",") {
			origin := strings.TrimRight(strings.TrimSpace(part), "/")
			if origin == "" {
				continue
			}
			if origin == "*" {
				allowAll = true
				continue
			}
			allowedSet[strings.ToLower(origin)] = true
		}
	}

	if allowAll {
		log.Printf("[SECURITY WARNING] ALLOWED_ORIGINS contains '*'. Pin your exact frontend domain in production.")
		return func(origin string) bool { return true }
	}

	if len(allowedSet) > 0 {
		log.Printf("[SECURITY] CORS restricted to %d configured origin(s)", len(allowedSet))
		return func(origin string) bool {
			clean := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
			return allowedSet[clean]
		}
	}

	log.Printf("[SECURITY WARNING] ALLOWED_ORIGINS not set; allowing localhost and *.vercel.app origins. Set ALLOWED_ORIGINS in production to lock CORS to your exact frontend domain.")
	return func(origin string) bool {
		clean := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
		if clean == "" {
			return false
		}
		if strings.HasPrefix(clean, "http://localhost:") ||
			clean == "http://localhost" ||
			strings.HasPrefix(clean, "http://127.0.0.1:") ||
			clean == "http://127.0.0.1" {
			return true
		}
		if strings.HasPrefix(clean, "https://") && strings.HasSuffix(clean, ".vercel.app") {
			return true
		}
		return false
	}
}

func main() {
	_ = godotenv.Load()

	if err := database.InitAll(); err != nil {
		log.Fatalf("Database initialization failed: %v", err)
	}
	defer database.CloseAll()

	app := fiber.New(fiber.Config{
		AppName:      "ALAB FC v" + routes.AppVersion,
		BodyLimit:    2 * 1024 * 1024,
		ReadTimeout:  20 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  60 * time.Second,
		ProxyHeader:  fiber.HeaderXForwardedFor,
	})

	app.Use(recover.New())
	app.Use(helmet.New())
	app.Use(cors.New(cors.Config{
		AllowOriginsFunc: buildCORSOriginChecker(),
		AllowHeaders:     "Origin, Content-Type, Accept, Authorization, X-Admin-Secret, X-Cron-Secret",
		AllowMethods:     "GET, POST, PUT, PATCH, DELETE, OPTIONS",
	}))
	app.Use(logger.New())

	routes.SetupRoutes(app)
	handlers.StartOverdueSOAReminderScheduler()

	port := os.Getenv("PORT")
	if port == "" {
		port = "4000"
	}

	log.Fatal(app.Listen("0.0.0.0:" + port))
}
