// Copyright (C) 2026 HeratXD
// Licensed under the GNU Affero General Public License v3.0.

// StealthLink Plugin for NekoBox for Android
//
// Поддерживаются два способа запуска:
//
// 1) Shadowsocks SIP003 — через переменные окружения:
//
//	SS_REMOTE_HOST      — адрес StealthLink сервера
//	SS_REMOTE_PORT      — порт StealthLink сервера
//	SS_LOCAL_HOST       — localhost (127.0.0.1)
//	SS_LOCAL_PORT       — порт для SOCKS5 (NekoBox сам выбирает)
//	SS_PLUGIN_OPTIONS   — доп. параметры в формате key=val;key2=val2
//
// 2) SagerNet JS API — через CLI-аргументы (см. buildAllConfig в
// js/plugin_stealthlink/stealthlink.js, компилятор конфига отдаёт
// nekoCommands вида "%exe% -server ... -psk ..."):
//
//	-server <host:port>  -psk <key>        -sni <hostname>
//	-transport <tls|quic>                  -fingerprint <fp>
//	-socks <host:port>    -path <path>     -insecure=true
//	-no-padding=true      -no-stealth=true -log <path>  -sub <url>
//
// Явно переданные CLI-флаги выигрывают у env/SS_PLUGIN_OPTIONS.
//
// Поддерживаемые ключи в SS_PLUGIN_OPTIONS:
//   psk=<key>            pre-shared key (обязательный)
//   sni=<hostname>       SNI для TLS
//   transport=<tls|quic> транспорт (по умолчанию: tls)
//   path=<path>          секретный HTTP путь (по умолчанию: /api/v2/sync)
//   fingerprint=<fp>     uTLS fingerprint (chrome/firefox/ios/android/random)
//   insecure=true        отключить проверку TLS сертификата
//   no-padding=true      отключить паддинг
//   no-stealth=true      отключить stealth-фичи
//   sub=<url>            subscription URL (stealthlink://...)
//   log=<path>           путь к файлу логов

package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"stealthlink/core/transport"
)

// parsePluginOptions разбирает строку формата "key=val;key2=val2"
// с поддержкой экранирования: \; \= \\
func parsePluginOptions(opts string) map[string]string {
	result := make(map[string]string)
	if opts == "" {
		return result
	}

	var key, val strings.Builder
	inVal := false
	escaped := false

	for _, ch := range opts {
		if escaped {
			if inVal {
				val.WriteRune(ch)
			} else {
				key.WriteRune(ch)
			}
			escaped = false
			continue
		}
		switch ch {
		case '\\':
			escaped = true
		case '=':
			if !inVal {
				inVal = true
			} else {
				val.WriteRune(ch)
			}
		case ';':
			if inVal {
				result[key.String()] = val.String()
			} else if key.Len() > 0 {
				result[key.String()] = ""
			}
			key.Reset()
			val.Reset()
			inVal = false
		default:
			if inVal {
				val.WriteRune(ch)
			} else {
				key.WriteRune(ch)
			}
		}
	}
	// последний ключ
	if inVal {
		result[key.String()] = val.String()
	} else if key.Len() > 0 {
		result[key.String()] = ""
	}

	return result
}

// cliOptions — аргументы SagerNet JS-API запуска (nekoCommands).
type cliOptions struct {
	server      string
	psk         string
	sni         string
	transport   string
	secretPath  string
	fingerprint string
	socks       string
	logPath     string
	sub         string
	insecure    bool
	noPadding   bool
	noStealth   bool
}

// parseCLIArgs парсит args (без argv[0]) и возвращает, какие флаги были явно заданы.
func parseCLIArgs(args []string) (cliOptions, map[string]bool, error) {
	var cli cliOptions
	fs := flag.NewFlagSet("stealthlink", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cli.server, "server", "", "server address host:port")
	fs.StringVar(&cli.psk, "psk", "", "pre-shared key")
	fs.StringVar(&cli.sni, "sni", "", "TLS SNI hostname")
	fs.StringVar(&cli.transport, "transport", "", "tls|quic")
	fs.StringVar(&cli.fingerprint, "fingerprint", "", "uTLS fingerprint")
	fs.StringVar(&cli.socks, "socks", "", "local SOCKS5 address host:port")
	fs.StringVar(&cli.secretPath, "path", "", "secret HTTP path")
	fs.StringVar(&cli.logPath, "log", "", "log file path")
	fs.StringVar(&cli.sub, "sub", "", "subscription URL (stealthlink://...)")
	fs.BoolVar(&cli.insecure, "insecure", false, "skip TLS certificate verification")
	fs.BoolVar(&cli.noPadding, "no-padding", false, "disable padding")
	fs.BoolVar(&cli.noStealth, "no-stealth", false, "disable stealth features")
	if err := fs.Parse(args); err != nil {
		return cli, nil, err
	}
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return cli, set, nil
}

// buildClientConfig собирает конфиг клиента из env (SIP003), opts (SS_PLUGIN_OPTIONS)
// и CLI-флагов. Явно заданные непустые CLI-значения выигрывают у env/opts.
func buildClientConfig(getEnv func(string) string, opts map[string]string, cli cliOptions, cliSet map[string]bool) (transport.ClientConfig, error) {
	get := func(key, fallback string) string {
		if v := getEnv(key); v != "" {
			return v
		}
		return fallback
	}
	// pick: CLI (если задан и непуст) > opts > fallback.
	pick := func(cliVal, cliName, optKey, fallback string) string {
		v := opts[optKey]
		if cliSet[cliName] && cliVal != "" {
			v = cliVal
		}
		if v == "" {
			v = fallback
		}
		return v
	}
	pickBool := func(cliVal bool, cliName, optKey string) bool {
		v, _ := strconv.ParseBool(opts[optKey])
		if cliSet[cliName] {
			v = cliVal
		}
		return v
	}

	subURL := pick(cli.sub, "sub", "sub", "")

	var subscription *transport.SubscriptionConfig
	if subURL != "" {
		sub, err := transport.DecodeSubscriptionURL(subURL)
		if err != nil {
			return transport.ClientConfig{}, fmt.Errorf("[StealthLink] невалидный subscription URL: %w", err)
		}
		subscription = sub
	}

	// Адрес сервера: CLI -server > SS_REMOTE_HOST:SS_REMOTE_PORT.
	serverAddr := ""
	if cliSet["server"] && cli.server != "" {
		serverAddr = cli.server
	} else if remoteHost := getEnv("SS_REMOTE_HOST"); remoteHost != "" {
		serverAddr = fmt.Sprintf("%s:%s", remoteHost, get("SS_REMOTE_PORT", "443"))
	}
	if subURL == "" && serverAddr == "" {
		return transport.ClientConfig{}, fmt.Errorf("[StealthLink] SS_REMOTE_HOST не задан и sub=/-sub не указан")
	}

	// SOCKS5: CLI -socks > SS_LOCAL_HOST:SS_LOCAL_PORT.
	socksAddr := fmt.Sprintf("%s:%s", get("SS_LOCAL_HOST", "127.0.0.1"), get("SS_LOCAL_PORT", "1080"))
	if cliSet["socks"] && cli.socks != "" {
		socksAddr = cli.socks
	}

	psk := pick(cli.psk, "psk", "psk", "")
	if psk == "" && subURL == "" {
		return transport.ClientConfig{}, fmt.Errorf("[StealthLink] psk= обязателен в SS_PLUGIN_OPTIONS или -psk (или использовать sub=)")
	}

	paddingCfg := transport.DefaultPaddingConfig()
	if pickBool(cli.noPadding, "no-padding", "no-padding") {
		paddingCfg.Enabled = false
	}
	stealthCfg := transport.DefaultStealthConfig()
	if pickBool(cli.noStealth, "no-stealth", "no-stealth") {
		stealthCfg.Enabled = false
	}

	return transport.ClientConfig{
		ServerAddr:   serverAddr,
		PSK:          psk,
		SNI:          pick(cli.sni, "sni", "sni", ""),
		Transport:    pick(cli.transport, "transport", "transport", "tls"),
		SecretPath:   pick(cli.secretPath, "path", "path", "/api/v2/sync"),
		SOCKSAddr:    socksAddr,
		InsecureSkip: pickBool(cli.insecure, "insecure", "insecure"),
		PaddingCfg:   paddingCfg,
		StealthCfg:   stealthCfg,
		Subscription: subscription,
		Fingerprint:  pick(cli.fingerprint, "fingerprint", "fingerprint", "chrome"),
	}, nil
}

func main() {
	cli, cliSet, err := parseCLIArgs(os.Args[1:])
	if err != nil {
		log.Fatalf("[StealthLink] невалидные аргументы: %v", err)
	}

	opts := parsePluginOptions(os.Getenv("SS_PLUGIN_OPTIONS"))

	// === Настройка логирования ===
	logPath := opts["log"]
	if cliSet["log"] && cli.logPath != "" {
		logPath = cli.logPath
	}
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err == nil {
			log.SetOutput(f)
			defer f.Close()
		}
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("[StealthLink Plugin v0.1.0] Starting...")

	cfg, err := buildClientConfig(os.Getenv, opts, cli, cliSet)
	if err != nil {
		log.Fatal(err)
	}

	client := transport.NewClient(cfg)

	log.Printf("[StealthLink] Transport:  %s", cfg.Transport)
	log.Printf("[StealthLink] SOCKS5:     %s", cfg.SOCKSAddr)
	log.Printf("[StealthLink] Fingerprint: %s", cfg.Fingerprint)
	if cfg.ServerAddr != "" {
		log.Printf("[StealthLink] Server:     %s", cfg.ServerAddr)
	}
	if cfg.Subscription != nil {
		log.Printf("[StealthLink] Servers:    %d (подписка)", len(cfg.Subscription.Servers))
	}

	// Graceful shutdown по SIGTERM от NekoBox
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-sigCh
		log.Printf("[StealthLink] Получен сигнал %v, завершаем...", sig)
		client.Stop()
		os.Exit(0)
	}()

	if err := client.Start(); err != nil {
		log.Fatalf("[StealthLink] Ошибка клиента: %v", err)
	}
}
