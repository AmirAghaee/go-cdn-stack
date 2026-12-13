package config

import (
	"log"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	CachePurgeEdges              string        `mapstructure:"CACHE_PURGE_EDGES"`
	AppURL                       string        `mapstructure:"APP_URL"`
	MongoURI                     string        `mapstructure:"MONGO_URI"`
	DB                           string        `mapstructure:"MONGO_DB"`
	NatsURL                      string        `mapstructure:"NATS_URL"`
	JWTSecret                    string        `mapstructure:"JWT_SECRET"`
	JWTDuration                  time.Duration `mapstructure:"JWT_DURATION"`
	EdgeServiceToken             string        `mapstructure:"EDGE_SERVICE_TOKEN"`
	PowerDNSURL                  string        `mapstructure:"POWERDNS_URL"`
	PowerDNSKey                  string        `mapstructure:"POWERDNS_API_KEY"`
	PowerDNSAddress              string        `mapstructure:"POWERDNS_DNS_ADDRESS"`
	DNSZoneName                  string        `mapstructure:"DNS_ZONE_NAME"`
	DNSZoneNameserver            string        `mapstructure:"DNS_ZONE_NAMESERVER"`
	DNSZoneHostmaster            string        `mapstructure:"DNS_ZONE_HOSTMASTER"`
	DNSZoneNameserverAddress     string        `mapstructure:"DNS_ZONE_NAMESERVER_ADDRESS"`
	DNSManagedNameservers        string        `mapstructure:"DNS_MANAGED_NAMESERVERS"`
	CertificateManagementEnabled bool          `mapstructure:"CERTIFICATE_MANAGEMENT_ENABLED"`
	CertificateEncryptionKey     string        `mapstructure:"CERTIFICATE_ENCRYPTION_KEY"`
	CertificateDirectory         string        `mapstructure:"CERTIFICATE_ACME_DIRECTORY_URL"`
	CertificateRootURL           string        `mapstructure:"CERTIFICATE_ACME_ROOT_URL"`
	CertificateTransportCA       string        `mapstructure:"CERTIFICATE_ACME_TRANSPORT_CA_FILE"`
}

func Load() *Config {
	v := viper.New()
	v.SetEnvPrefix("")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	v.SetDefault("CACHE_PURGE_EDGES", "")
	v.SetDefault("APP_URL", "127.0.0.1:9001")
	v.SetDefault("MONGO_URI", "mongodb://admin:admin@localhost:27017")
	v.SetDefault("MONGO_DB", "cdndb")
	v.SetDefault("NATS_URL", "nats://localhost:4222")
	v.SetDefault("JWT_SECRET", "default-secret-change-me")
	v.SetDefault("JWT_DURATION", "24h")
	v.SetDefault("EDGE_SERVICE_TOKEN", "local-edge-service-token")
	v.SetDefault("POWERDNS_URL", "")
	v.SetDefault("POWERDNS_API_KEY", "")
	v.SetDefault("POWERDNS_DNS_ADDRESS", "")
	v.SetDefault("DNS_ZONE_NAME", "")
	v.SetDefault("DNS_ZONE_NAMESERVER", "")
	v.SetDefault("DNS_ZONE_HOSTMASTER", "")
	v.SetDefault("DNS_ZONE_NAMESERVER_ADDRESS", "")
	v.SetDefault("DNS_MANAGED_NAMESERVERS", "")
	v.SetDefault("CERTIFICATE_MANAGEMENT_ENABLED", false)
	v.SetDefault("CERTIFICATE_ENCRYPTION_KEY", "")
	v.SetDefault("CERTIFICATE_ACME_DIRECTORY_URL", "https://acme-v02.api.letsencrypt.org/directory")
	v.SetDefault("CERTIFICATE_ACME_ROOT_URL", "")
	v.SetDefault("CERTIFICATE_ACME_TRANSPORT_CA_FILE", "")

	v.SetConfigName(".env")
	v.SetConfigType("env")
	v.AddConfigPath(".")
	v.AddConfigPath("./config")
	_ = v.ReadInConfig()

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		log.Fatalf("unable to unmarshal config: %v", err)
	}
	if cfg.JWTDuration == 0 {
		duration, err := time.ParseDuration(v.GetString("JWT_DURATION"))
		if err != nil {
			log.Fatalf("invalid JWT_DURATION: %v", err)
		}
		cfg.JWTDuration = duration
	}
	return &cfg
}
