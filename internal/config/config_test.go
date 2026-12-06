package config

import (
	"os"
	"testing"
)

func TestLoad_FlagdDefaultsAndBadPort(t *testing.T) {
	t.Setenv("FLAGD_HOST", "")
	t.Setenv("FLAGD_PORT", "")
	if err := os.Unsetenv("FLAGD_HOST"); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv("FLAGD_PORT"); err != nil {
		t.Fatal(err)
	}
	c := Load()
	if c.FlagdHost != "" || c.FlagdPort != 8013 {
		t.Fatalf("defaults: %#v", c)
	}
	for _, port := range []string{"99999", "0", "-1", "abc"} {
		t.Setenv("FLAGD_PORT", port)
		if got := Load().FlagdPort; got != 8013 {
			t.Errorf("port %q = %d", port, got)
		}
	}
	t.Setenv("FLAGD_HOST", "x")
	t.Setenv("FLAGD_PORT", "9000")
	c = Load()
	if c.FlagdHost != "x" || c.FlagdPort != 9000 {
		t.Fatalf("configured: %#v", c)
	}
}
