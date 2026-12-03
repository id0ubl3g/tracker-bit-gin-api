package config

import (
	"log"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	AppPort            string
	GinMode            string
	MongoURI           string
	MongoDatabase      string
	RedisURL           string
	CORSAllowedOrigins []string
	CheckInterval      time.Duration
	ConnectivityHosts  []string
}

func Load() Config {
	_ = godotenv.Load(".env")

	return Config{
		AppPort:            getEnv("APP_PORT", "8080"),
		GinMode:            getEnv("GIN_MODE", "debug"),
		MongoURI:           getEnv("MONGODB_URI", "mongodb://localhost:27017"),
		MongoDatabase:      getEnv("MONGODB_DATABASE", "trackerbit"),
		RedisURL:           getEnv("REDIS_URL", "redis://localhost:6379"),
		CORSAllowedOrigins: splitList(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:5173")),
		CheckInterval:      getDuration("CHECK_INTERVAL", time.Minute),
		ConnectivityHosts:  getList("CONNECTIVITY_CHECK_HOSTS", "cloudflare.com,google.com,amazon.com"),
	}
}

func getDuration(key string, fallback time.Duration) time.Duration {
	raw := getEnv(key, "")
	if raw == "" {
		return fallback
	}
	if strings.EqualFold(raw, "off") {
		return 0
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		log.Printf("%s inválido (%q), usando %s", key, raw, fallback)
		return fallback
	}
	return value
}

func getList(key, fallback string) []string {
	raw := getEnv(key, fallback)
	if strings.EqualFold(raw, "off") {
		return nil
	}
	return splitList(raw)
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return fallback
}

func splitList(value string) []string {
	var items []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}
