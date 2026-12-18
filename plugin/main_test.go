// Copyright (C) 2026 HeratXD
// Licensed under the GNU Affero General Public License v3.0.

package main

import (
	"strings"
	"testing"

	"stealthlink/core/transport"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// Аргументы ровно такие, какие отдаёт JS-плагин (buildAllConfig в stealthlink.js).
func TestParseCLIArgs_JsStyle(t *testing.T) {
	cli, set, err := parseCLIArgs([]string{
		"-server", "1.2.3.4:8443",
		"-psk", "secret",
		"-sni", "www.example.com",
		"-transport", "quic",
		"-fingerprint", "firefox",
		"-socks", "127.0.0.1:10808",
		"-path", "/hidden",
		"-insecure=true",
		"-no-padding=true",
	})
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	if cli.server != "1.2.3.4:8443" || cli.psk != "secret" || cli.sni != "www.example.com" ||
		cli.transport != "quic" || cli.fingerprint != "firefox" || cli.socks != "127.0.0.1:10808" ||
		cli.secretPath != "/hidden" || !cli.insecure || !cli.noPadding || cli.noStealth {
		t.Fatalf("unexpected cli: %+v", cli)
	}
	for _, k := range []string{"server", "psk", "sni", "transport", "fingerprint", "socks", "path", "insecure", "no-padding"} {
		if !set[k] {
			t.Fatalf("flag %q not marked set", k)
		}
	}
	if set["no-stealth"] {
		t.Fatal("no-stealth must not be marked set")
	}
}

func TestParseCLIArgs_UnknownFlagErrors(t *testing.T) {
	if _, _, err := parseCLIArgs([]string{"-bogus", "x"}); err == nil {
		t.Fatal("expected error on unknown flag")
	}
}

// Чистый JS-путь: нет ни env, ни SS_PLUGIN_OPTIONS — только CLI.
func TestBuildClientConfig_FromCLIOnly(t *testing.T) {
	cli, set, err := parseCLIArgs([]string{
		"-server", "1.2.3.4:8443", "-psk", "secret", "-sni", "www.example.com",
		"-transport", "quic", "-fingerprint", "firefox", "-socks", "127.0.0.1:10808",
		"-path", "/hidden", "-insecure=true", "-no-stealth=true",
	})
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	cfg, err := buildClientConfig(envFrom(nil), map[string]string{}, cli, set)
	if err != nil {
		t.Fatalf("buildClientConfig: %v", err)
	}
	if cfg.ServerAddr != "1.2.3.4:8443" || cfg.PSK != "secret" || cfg.SNI != "www.example.com" ||
		cfg.Transport != "quic" || cfg.Fingerprint != "firefox" || cfg.SOCKSAddr != "127.0.0.1:10808" ||
		cfg.SecretPath != "/hidden" || !cfg.InsecureSkip {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.StealthCfg.Enabled {
		t.Fatal("stealth must be disabled by -no-stealth=true")
	}
	if !cfg.PaddingCfg.Enabled {
		t.Fatal("padding must stay enabled by default")
	}
}

// SIP003-путь как раньше: только env + SS_PLUGIN_OPTIONS.
func TestBuildClientConfig_FromSIP003EnvOnly(t *testing.T) {
	env := envFrom(map[string]string{
		"SS_REMOTE_HOST": "10.0.0.1", "SS_REMOTE_PORT": "443",
		"SS_LOCAL_HOST": "127.0.0.1", "SS_LOCAL_PORT": "18080",
	})
	opts := parsePluginOptions("psk=envkey;sni=a.example;transport=tls;fingerprint=chrome;no-padding=true")
	cfg, err := buildClientConfig(env, opts, cliOptions{}, map[string]bool{})
	if err != nil {
		t.Fatalf("buildClientConfig: %v", err)
	}
	if cfg.ServerAddr != "10.0.0.1:443" || cfg.PSK != "envkey" || cfg.SOCKSAddr != "127.0.0.1:18080" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.Transport != "tls" || cfg.SecretPath != "/api/v2/sync" || cfg.Fingerprint != "chrome" {
		t.Fatalf("bad defaults: %+v", cfg)
	}
	if cfg.PaddingCfg.Enabled {
		t.Fatal("padding must be disabled by no-padding=true opt")
	}
}

// CLI задан явно — выигрывает у env и opts.
func TestBuildClientConfig_CLIPriority(t *testing.T) {
	env := envFrom(map[string]string{
		"SS_REMOTE_HOST": "10.0.0.1", "SS_REMOTE_PORT": "443",
		"SS_LOCAL_HOST": "127.0.0.1", "SS_LOCAL_PORT": "18080",
	})
	opts := map[string]string{"psk": "envkey", "sni": "env.example", "transport": "tls"}
	cli, set, err := parseCLIArgs([]string{"-server", "1.2.3.4:8443", "-psk", "clikey", "-socks", "127.0.0.1:10808"})
	if err != nil {
		t.Fatalf("parseCLIArgs: %v", err)
	}
	cfg, err := buildClientConfig(env, opts, cli, set)
	if err != nil {
		t.Fatalf("buildClientConfig: %v", err)
	}
	if cfg.ServerAddr != "1.2.3.4:8443" || cfg.PSK != "clikey" || cfg.SOCKSAddr != "127.0.0.1:10808" {
		t.Fatalf("CLI must win: %+v", cfg)
	}
	if cfg.SNI != "env.example" { // не передан в CLI — остаётся из opts
		t.Fatalf("sni from opts lost: %+v", cfg)
	}
}

func TestBuildClientConfig_Defaults(t *testing.T) {
	opts := map[string]string{"psk": "k"}
	env := envFrom(map[string]string{"SS_REMOTE_HOST": "10.0.0.1"})
	cfg, err := buildClientConfig(env, opts, cliOptions{}, map[string]bool{})
	if err != nil {
		t.Fatalf("buildClientConfig: %v", err)
	}
	if cfg.ServerAddr != "10.0.0.1:443" || cfg.SOCKSAddr != "127.0.0.1:1080" ||
		cfg.Transport != "tls" || cfg.SecretPath != "/api/v2/sync" || cfg.Fingerprint != "chrome" {
		t.Fatalf("bad defaults: %+v", cfg)
	}
}

func TestBuildClientConfig_MissingServer(t *testing.T) {
	_, err := buildClientConfig(envFrom(nil), map[string]string{"psk": "k"}, cliOptions{}, map[string]bool{})
	if err == nil || !strings.Contains(err.Error(), "SS_REMOTE_HOST") {
		t.Fatalf("expected SS_REMOTE_HOST error, got %v", err)
	}
}

func TestBuildClientConfig_MissingPSK(t *testing.T) {
	env := envFrom(map[string]string{"SS_REMOTE_HOST": "10.0.0.1"})
	_, err := buildClientConfig(env, map[string]string{}, cliOptions{}, map[string]bool{})
	if err == nil || !strings.Contains(err.Error(), "psk=") {
		t.Fatalf("expected psk= error, got %v", err)
	}
}

func TestBuildClientConfig_Subscription(t *testing.T) {
	subURL, err := transport.EncodeSubscriptionURL(&transport.SubscriptionConfig{
		Name: "test",
		Servers: []transport.ServerEntry{
			{Address: "1.2.3.4:443", PSK: "subkey", SNI: "s.example", Transport: "tls"},
		},
	})
	if err != nil {
		t.Fatalf("encode sub: %v", err)
	}
	opts := map[string]string{"sub": subURL}
	cfg, err := buildClientConfig(envFrom(nil), opts, cliOptions{}, map[string]bool{})
	if err != nil {
		t.Fatalf("buildClientConfig with sub: %v", err)
	}
	if cfg.Subscription == nil || len(cfg.Subscription.Servers) != 1 {
		t.Fatalf("subscription not decoded: %+v", cfg.Subscription)
	}
}

func TestBuildClientConfig_InvalidSubscription(t *testing.T) {
	opts := map[string]string{"sub": "stealthlink://!!!not-base64!!!"}
	_, err := buildClientConfig(envFrom(nil), opts, cliOptions{}, map[string]bool{})
	if err == nil {
		t.Fatal("expected error on invalid subscription URL")
	}
}

func TestParsePluginOptions_Escapes(t *testing.T) {
	opts := parsePluginOptions(`psk=a\;b;sni=x\=y;bare;k=v=w`)
	if opts["psk"] != "a;b" || opts["sni"] != "x=y" || opts["bare"] != "" || opts["k"] != "v=w" {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if got := parsePluginOptions(""); len(got) != 0 {
		t.Fatalf("empty opts must be empty, got %+v", got)
	}
}
