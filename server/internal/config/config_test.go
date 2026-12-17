package config

import (
	"testing"
	"time"
)

func TestFromEnvDefaults(t *testing.T) {
	t.Setenv("IM_HTTP_ADDR", "")
	t.Setenv("IM_SHUTDOWN_TIMEOUT", "")

	c, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if c.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want %q", c.HTTPAddr, ":8080")
	}
	if c.ShutdownTimeout != 15*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 15s", c.ShutdownTimeout)
	}
}

func TestFromEnvOverrides(t *testing.T) {
	t.Setenv("IM_HTTP_ADDR", "127.0.0.1:9000")
	t.Setenv("IM_SHUTDOWN_TIMEOUT", "3s")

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
}

func TestFromEnvRejectsBadTimeout(t *testing.T) {
	for _, v := range []string{"abc", "0s", "-1s"} {
		t.Setenv("IM_SHUTDOWN_TIMEOUT", v)
		if _, err := FromEnv(); err == nil {
			t.Errorf("IM_SHUTDOWN_TIMEOUT=%q: want error, got nil", v)
		}
	}
}
