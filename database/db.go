package database

import (
	"database/sql"
	"fmt"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Config struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	Database string `json:"database"`
	SSLMode  string `json:"ssl_mode"`
	DSN      string `json:"dsn,omitempty"`
}

type DBStats struct {
	Status     string  `json:"status"`
	Storage    string  `json:"storage_used"`
	SizeMB     float64 `json:"storage_mb"`
	SizeBytes  int64   `json:"storage_bytes"`
	TableCount int64   `json:"tables"`
}

var (
	mu      sync.RWMutex
	clients = make(map[string]*gorm.DB)
)

const DefaultName = "default"

func (c Config) BuildDSN() string {
	if strings.TrimSpace(c.DSN) != "" {
		return strings.TrimSpace(c.DSN)
	}
	port := strings.TrimSpace(c.Port)
	if port == "" {
		port = "5432"
	}
	sslMode := strings.TrimSpace(c.SSLMode)
	if sslMode == "" {
		sslMode = "require"
	}
	return fmt.Sprintf(
		"host=%s user=%s password=%s dbname=%s port=%s sslmode=%s",
		strings.Trim(c.Host, "'\""),
		strings.Trim(c.User, "'\""),
		strings.Trim(c.Password, "'\""),
		strings.Trim(c.Database, "'\""),
		strings.Trim(port, "'\""),
		strings.Trim(sslMode, "'\""),
	)
}

func ConfigFromEnv(prefix string) (Config, error) {
	strictEncrypted := os.Getenv("STRICT_ENCRYPTED_ENV") == "true"

	var cachedKey []byte
	getKey := func() ([]byte, error) {
		if cachedKey != nil {
			return cachedKey, nil
		}
		k, err := ResolveMasterKey()
		if err != nil {
			return nil, err
		}
		cachedKey = k
		return cachedKey, nil
	}

	readField := func(name string, sensitive bool) (string, error) {
		val := strings.Trim(strings.TrimSpace(os.Getenv(prefix+name)), "'\"")
		if val == "" {
			return "", nil
		}
		if strings.HasPrefix(val, EncPrefix) {
			key, err := getKey()
			if err != nil {
				return "", err
			}
			return DecryptValue(val, key)
		}
		if strictEncrypted && sensitive {
			return "", fmt.Errorf("security violation: %s%s must be encrypted with ENC:", prefix, name)
		}
		return val, nil
	}

	host, err := readField("PGHOST", true)
	if err != nil {
		return Config{}, err
	}
	user, err := readField("PGUSER", true)
	if err != nil {
		return Config{}, err
	}
	pass, err := readField("PGPASSWORD", true)
	if err != nil {
		return Config{}, err
	}
	dbName, err := readField("PGDATABASE", true)
	if err != nil {
		return Config{}, err
	}
	dsn, err := readField("DATABASE_URL", true)
	if err != nil {
		return Config{}, err
	}
	port, err := readField("PGPORT", false)
	if err != nil {
		return Config{}, err
	}
	sslMode, err := readField("PGSSLMODE", false)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Host:     host,
		Port:     port,
		User:     user,
		Password: pass,
		Database: dbName,
		SSLMode:  sslMode,
		DSN:      dsn,
	}, nil
}

func inspectDBStorage(db *gorm.DB) DBStats {
	stats := DBStats{
		Status:  "connected",
		Storage: "0 B",
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB.Ping() != nil {
		stats.Status = "disconnected"
		return stats
	}

	var row struct {
		SizeBytes  int64
		SizePretty string
		TableCount int64
	}

	err = db.Raw(`
		SELECT 
			pg_database_size(current_database()) AS size_bytes,
			pg_size_pretty(pg_database_size(current_database())) AS size_pretty,
			(SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public') AS table_count
	`).Scan(&row).Error

	if err == nil {
		stats.SizeBytes = row.SizeBytes
		stats.SizeMB = math.Round((float64(row.SizeBytes)/(1024*1024))*100) / 100
		stats.Storage = fmt.Sprintf("%.2f MB (%s)", stats.SizeMB, row.SizePretty)
		stats.TableCount = row.TableCount
	}

	return stats
}

func Connect(name string, cfg Config) (*gorm.DB, error) {
	if name == "" {
		name = DefaultName
	}

	if strings.TrimSpace(cfg.DSN) == "" && strings.TrimSpace(cfg.Host) == "" {
		return nil, fmt.Errorf("db [%s] connection failed: PGHOST or DATABASE_URL environment variable is empty/not set", name)
	}

	dsn := cfg.BuildDSN()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	dsn = ""
	cfg.Password = ""
	cfg.DSN = ""

	if err != nil {
		return nil, fmt.Errorf("db [%s] connection failed: %w", name, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("db [%s] sql pool error: %w", name, err)
	}

	sqlDB.SetMaxIdleConns(2)
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("db [%s] ping failed: %w", name, err)
	}

	mu.Lock()
	clients[name] = db
	mu.Unlock()

	_ = db.Exec(`ALTER TABLE players ADD COLUMN IF NOT EXISTS is_scholar BOOLEAN NOT NULL DEFAULT FALSE`).Error
	_ = db.Exec(`ALTER TABLE training_sessions ADD COLUMN IF NOT EXISTS age_category_ids TEXT`).Error
	_ = db.Exec(`ALTER TABLE training_sessions ADD COLUMN IF NOT EXISTS remarks TEXT`).Error
	_ = db.Exec(`
		CREATE TABLE IF NOT EXISTS coach_attendance (
			coach_attendance_id SERIAL PRIMARY KEY,
			session_id INTEGER NOT NULL REFERENCES training_sessions(session_id) ON DELETE CASCADE,
			coach_user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
			status_id INTEGER REFERENCES genericreference(seqnum),
			check_in_time TIMESTAMPTZ,
			remarks TEXT,
			recorded_by INTEGER REFERENCES users(user_id) ON DELETE SET NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(session_id, coach_user_id)
		)
	`).Error

	_ = db.Exec(`ALTER TABLE soa_items ADD COLUMN IF NOT EXISTS tournament_id INTEGER REFERENCES tournaments(tournament_id) ON DELETE SET NULL`).Error
	_ = db.Exec(`
		CREATE TABLE IF NOT EXISTS soa_settings (
			setting_id SERIAL PRIMARY KEY,
			training_billing_mode VARCHAR(30) NOT NULL DEFAULT 'fixed_monthly',
			monthly_training_fee NUMERIC(10, 2) NOT NULL DEFAULT 1500.00,
			per_session_fee NUMERIC(10, 2) NOT NULL DEFAULT 250.00,
			default_registration_fee NUMERIC(10, 2) NOT NULL DEFAULT 500.00,
			default_jersey_fee NUMERIC(10, 2) NOT NULL DEFAULT 800.00,
			default_due_day INTEGER NOT NULL DEFAULT 15,
			scholar_exempt_training BOOLEAN NOT NULL DEFAULT TRUE,
			auto_pull_tournaments BOOLEAN NOT NULL DEFAULT TRUE,
			require_parent_consent_for_tournament_fee BOOLEAN NOT NULL DEFAULT FALSE,
			updated_by INTEGER REFERENCES users(user_id) ON DELETE SET NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`).Error
	_ = db.Exec(`INSERT INTO soa_settings (setting_id) VALUES (1) ON CONFLICT (setting_id) DO NOTHING`).Error

	stats := inspectDBStorage(db)
	log.Printf("[DB] Connected: %q | Storage: %s | Tables: %d", name, stats.Storage, stats.TableCount)
	return db, nil
}

func ConnectEnv(name, prefix string) (*gorm.DB, error) {
	cfg, err := ConfigFromEnv(prefix)
	if err != nil {
		return nil, err
	}
	return Connect(name, cfg)
}

func InitAll() error {
	environmentOnly := os.Getenv("DB_ENV_ONLY") == "true"

	if !environmentOnly {
		vaultPath := os.Getenv("ALAB_VAULT_FILE")
		if vaultPath == "" {
			vaultPath = DefaultVaultFile
		}

		if _, err := os.Stat(vaultPath); err == nil {
			key, err := ResolveMasterKey()
			if err != nil {
				return err
			}

			configs, err := LoadVault(vaultPath, key)
			if err != nil {
				return fmt.Errorf("database vault load failed: %w", err)
			}

			if len(configs) > 0 {
				for name, cfg := range configs {
					if _, err := Connect(name, cfg); err != nil {
						return err
					}
				}
				return nil
			}
		}
	}

	if _, err := ConnectEnv(DefaultName, ""); err != nil {
		return err
	}

	extraDBs := strings.TrimSpace(os.Getenv("DB_CONNECTIONS"))
	if extraDBs != "" {
		for _, rawName := range strings.Split(extraDBs, ",") {
			name := strings.TrimSpace(rawName)
			if name == "" || strings.EqualFold(name, DefaultName) {
				continue
			}

			prefix := strings.ToUpper(name) + "_"
			if _, err := ConnectEnv(name, prefix); err != nil {
				return err
			}
		}
	}

	return nil
}

func Get(name ...string) *gorm.DB {
	target := DefaultName
	if len(name) > 0 && name[0] != "" {
		target = name[0]
	}
	mu.RLock()
	defer mu.RUnlock()
	return clients[target]
}

func SQL(name ...string) (*sql.DB, error) {
	db := Get(name...)
	if db == nil {
		return nil, fmt.Errorf("database connection not found")
	}
	return db.DB()
}

func GetStorageStats(name ...string) DBStats {
	db := Get(name...)
	if db == nil {
		return DBStats{Status: "not_found"}
	}
	return inspectDBStorage(db)
}

func PingAll() map[string]DBStats {
	mu.RLock()
	defer mu.RUnlock()

	statuses := make(map[string]DBStats, len(clients))
	for name, db := range clients {
		statuses[name] = inspectDBStorage(db)
	}
	return statuses
}

func CloseAll() {
	mu.Lock()
	defer mu.Unlock()

	for name, db := range clients {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
			log.Printf("[DB] Closed connection: %q", name)
		}
	}
}
