package config

import (
	"testing"
	"time"
)

func TestFromEnvDefaults(t *testing.T) {
	t.Setenv("IM_HTTP_ADDR", "")
	t.Setenv("IM_SHUTDOWN_TIMEOUT", "")
	t.Setenv("IM_STUBS", "")
	t.Setenv("IM_DATA_DIR", "")

	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.Stubs {
		t.Error("Stubs = true, want false by default")
	}
	if c.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want %q", c.HTTPAddr, ":8080")
	}
	if c.ShutdownTimeout != 15*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 15s", c.ShutdownTimeout)
	}
	if c.DataDir != "/data" {
		t.Errorf("DataDir = %q, want /data", c.DataDir)
	}
}

func TestFromEnvOverrides(t *testing.T) {
	t.Setenv("IM_HTTP_ADDR", "127.0.0.1:9000")
	t.Setenv("IM_SHUTDOWN_TIMEOUT", "3s")
	t.Setenv("IM_DATA_DIR", "/srv/im")

	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.HTTPAddr != "127.0.0.1:9000" {
		t.Errorf("HTTPAddr = %q, want %q", c.HTTPAddr, "127.0.0.1:9000")
	}
	if c.ShutdownTimeout != 3*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 3s", c.ShutdownTimeout)
	}
	if c.DataDir != "/srv/im" {
		t.Errorf("DataDir = %q, want /srv/im", c.DataDir)
	}
}

func TestFromEnvStubs(t *testing.T) {
	for v, want := range map[string]bool{"": false, "off": false, "on": true, "true": true, "1": true} {
		t.Setenv("IM_STUBS", v)
		c, err := FromEnv()
		if err != nil {
			t.Fatalf("IM_STUBS=%q: FromEnv() error = %v", v, err)
		}
		if c.Stubs != want {
			t.Errorf("IM_STUBS=%q: Stubs = %v, want %v", v, c.Stubs, want)
		}
	}
	t.Setenv("IM_STUBS", "yes")
	if _, err := FromEnv(); err == nil {
		t.Error(`IM_STUBS="yes": want error, got nil`)
	}
}

func TestFromEnvRejectsBadTimeout(t *testing.T) {
	for _, v := range []string{"abc", "0s", "-1s"} {
		t.Setenv("IM_SHUTDOWN_TIMEOUT", v)
		if _, err := FromEnv(); err == nil {
			t.Errorf("IM_SHUTDOWN_TIMEOUT=%q: want error, got nil", v)
		}
	}
}

func TestFromEnvMySQLDSN(t *testing.T) {
	t.Setenv("IM_MYSQL_DSN", "im:secret@tcp(127.0.0.1:3306)/im")
	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.MySQLDSN != "im:secret@tcp(127.0.0.1:3306)/im" {
		t.Errorf("MySQLDSN = %q", c.MySQLDSN)
	}
}

func TestFromEnvClientDir(t *testing.T) {
	t.Setenv("IM_CLIENT_DIR", "/data/clients")
	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.ClientDir != "/data/clients" {
		t.Errorf("ClientDir = %q", c.ClientDir)
	}
}

func TestFromEnvRedisAndRabbitMQ(t *testing.T) {
	t.Setenv("IM_REDIS_ADDR", "127.0.0.1:6379")
	t.Setenv("IM_REDIS_PASSWORD", "pw")
	url := "amqp://im:" + "pw" + "@127.0.0.1:5672/"
	t.Setenv("IM_RABBITMQ_URL", url)
	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.RedisAddr != "127.0.0.1:6379" || c.RedisPassword != "pw" || c.RabbitMQURL != url {
		t.Errorf("Redis = %q %q, RabbitMQ = %q", c.RedisAddr, c.RedisPassword, c.RabbitMQURL)
	}
}

func TestWorkerMemory(t *testing.T) {
	for v, want := range map[string]int64{"": 4096, "512": 512, "8192": 8192, "511": 0, "4GB": 0, "-1": 0} {
		t.Setenv("IM_WORKER_MEMORY_MB", v)
		if c, err := FromEnv(); (err == nil) != (want > 0) || c.WorkerMemory != want<<20 {
			t.Errorf("%q = %d %v", v, c.WorkerMemory, err)
		}
	}
}

func TestP2PPlatforms(t *testing.T) {
	for v, want := range map[string]int{"": 1, "windows,android": 2, "windows,web": 0, "windows,": 0} {
		t.Setenv("IM_P2P_PLATFORMS", v)
		if c, err := FromEnv(); (err == nil) != (want > 0) || len(c.P2PPlatforms) != want {
			t.Errorf("%q = %v %v", v, c.P2PPlatforms, err)
		}
	}
}

func TestFromEnvSSOIssuer(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "https://im.local": true, "https://im.local:8443": true, "https://im.local/": false, "http://im.local": false,
		"im.local": false, "https://": false, "https://u@im.local": false} {
		t.Setenv("IM_SSO_ISSUER", v)
		if c, err := FromEnv(); (err == nil) != ok || ok && c.SSOIssuer != v {
			t.Errorf("%q = %q %v", v, c.SSOIssuer, err)
		}
	}
}
