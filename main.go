package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/khatru"
	"github.com/kelseyhightower/envconfig"
	"github.com/rs/cors"
	"github.com/rs/zerolog"
)

type Settings struct {
	Port                string `envconfig:"PORT" default:"2999"`
	Domain              string `envconfig:"DOMAIN" default:"njump.me"`
	ServiceURL          string `envconfig:"SERVICE_URL"`
	InternalDBPath      string `envconfig:"DISK_CACHE_PATH" default:"/tmp/njump-internal"`
	EventStorePath      string `envconfig:"EVENT_STORE_PATH" default:"/tmp/njump-db"`
	KVStorePath         string `envconfig:"KV_STORE_PATH" default:"/tmp/njump-kv"`
	HintsMemoryDumpPath string `envconfig:"HINTS_SAVE_PATH" default:"/tmp/njump-hints.json"`
	TailwindDebug       bool   `envconfig:"TAILWIND_DEBUG"`
	RelayConfigPath     string `envconfig:"RELAY_CONFIG_PATH"`
	ClientsConfigPath   string `envconfig:"CLIENTS_CONFIG_PATH"`
	MediaAlertAPIKey    string `envconfig:"MEDIA_ALERT_API_KEY"`
	ErrorLogPath        string `envconfig:"ERROR_LOG_PATH" default:"/tmp/njump-errors.jsonl"`
	CacheRetentionDays  int    `envconfig:"CACHE_RETENTION_DAYS" default:"13"`
	CacheMaxEvents      int    `envconfig:"CACHE_MAX_EVENTS" default:"0"`
	LaraAccessKeyID     string `envconfig:"LARA_ACCESS_KEY_ID"`
	LaraAccessKeySecret string `envconfig:"LARA_ACCESS_KEY_SECRET"`
	TranslateDailyChars int    `envconfig:"TRANSLATE_DAILY_CHARS" default:"100000"`

	BlockedUserAgents []string `envconfig:"BLOCKED_USER_AGENTS"`

	TrustedPubKeysHex []string `envconfig:"TRUSTED_PUBKEYS"`
	trustedPubKeys    []nostr.PubKey
}

//go:embed static/*
var static embed.FS

//go:embed clients.json
var embeddedClientsJSON []byte

//go:embed relay-config.json
var embeddedRelayConfigJSON []byte

var (
	s   Settings
	log = zerolog.New(os.Stderr).Output(zerolog.ConsoleWriter{Out: os.Stdout}).
		With().Timestamp().Logger()
	tailwindDebugStuff template.HTML
)

func main() {
	err := envconfig.Process("", &s)
	if err != nil {
		log.Fatal().Err(err).Msg("couldn't process envconfig")
		return
	} else {
		if canonicalHost := os.Getenv("CANONICAL_HOST"); canonicalHost != "" {
			s.Domain = canonicalHost
		}

		s.trustedPubKeys = make([]nostr.PubKey, len(s.TrustedPubKeysHex))
		for i, pkhex := range s.TrustedPubKeysHex {
			s.trustedPubKeys[i] = nostr.MustPubKeyFromHex(pkhex)
		}
	}

	if len(s.trustedPubKeys) == 0 {
		s.trustedPubKeys = defaultTrustedPubKeys
	}

	if s.CacheRetentionDays < 1 {
		log.Fatal().Int("value", s.CacheRetentionDays).Msg("CACHE_RETENTION_DAYS must be a positive integer")
	}
	if s.CacheMaxEvents < 0 {
		log.Fatal().Int("value", s.CacheMaxEvents).Msg("CACHE_MAX_EVENTS must not be negative")
	}

	s.BlockedUserAgents = cleanUserAgents(s.BlockedUserAgents)

	// eventstore and nostr system
	defer initSystem()()

	var embeddedRelayConfig RelayConfig
	err = json.Unmarshal(embeddedRelayConfigJSON, &embeddedRelayConfig)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to parse embedded relay config")
		return
	}
	setRelayConfig(embeddedRelayConfig)
	if s.RelayConfigPath != "" {
		configr, err := os.ReadFile(s.RelayConfigPath)
		if err != nil {
			log.Fatal().Err(err).Msgf("failed to load %q", s.RelayConfigPath)
			return
		}
		err = json.Unmarshal(configr, &relayConfig)
		if err != nil {
			log.Fatal().Err(err).Msgf("failed to load %q", s.RelayConfigPath)
			return
		}
		setRelayConfig(relayConfig)
	}

	// relay connections and nip11 requests go through the default client, and visitors
	// can choose the relay
	http.DefaultClient.Transport = newRelayTransport(slices.Concat(
		sys.RelayListRelays.URLs,
		sys.FollowListRelays.URLs,
		sys.MetadataRelays.URLs,
		sys.FallbackRelays.URLs,
		sys.JustIDRelays.URLs,
	))

	if s.ClientsConfigPath != "" {
		data, err := os.ReadFile(s.ClientsConfigPath)
		if err != nil {
			log.Fatal().Err(err).Msg("failed to load clients config")
			return
		}
		if err := json.Unmarshal(data, &clientConfig); err != nil {
			log.Fatal().Err(err).Msg("failed to parse clients config")
			return
		}
	} else {
		if err := json.Unmarshal(embeddedClientsJSON, &clientConfig); err != nil {
			log.Fatal().Err(err).Msg("failed to parse embedded clients config")
			return
		}
	}

	// if we're in tailwind debug mode, initialize the runtime tailwind stuff
	if s.TailwindDebug {
		configb, err := os.ReadFile("tailwind.config.js")
		if err != nil {
			log.Fatal().Err(err).Msg("failed to load tailwind.config.js")
			return
		}
		config := strings.Replace(
			strings.Replace(
				string(configb),
				"plugins: [require('@tailwindcss/typography')]", "", 1,
			),
			"module.exports", "tailwind.config", 1,
		)

		styleb, err := os.ReadFile("base.css")
		if err != nil {
			log.Fatal().Err(err).Msg("failed to load base.css")
			return
		}
		style := string(styleb)

		tailwindDebugStuff = template.HTML(fmt.Sprintf("<script src=\"https://cdn.tailwindcss.com?plugins=typography\"></script><script>\n%s</script><style type=\"text/tailwindcss\">%s</style>", config, style))
	}

	// image rendering stuff
	initializeImageDrawingStuff()

	// initialize routines
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go updateArchives(ctx)
	go deleteOldCachedEvents(ctx, s.CacheRetentionDays, s.CacheMaxEvents)
	go outboxHintsFileLoaderSaver(ctx)

	// expose our internal cache as a relay (mostly for debugging purposes)
	relay := khatru.NewRelay()
	if strings.HasSuffix(strings.Split(s.Domain, ":")[0], "localhost") {
		relay.ServiceURL = "http://" + s.Domain
	} else {
		relay.ServiceURL = "https://" + s.Domain
	}
	relay.UseEventstore(sys.Store, DB_MAX_LIMIT)
	relay.OnEvent = func(ctx context.Context, event nostr.Event) (reject bool, msg string) {
		return true, "this relay is not writable"
	}

	// admin
	setupRelayManagement(relay)

	// routes
	mux := relay.Router()
	mux.Handle("/njump/static/", http.StripPrefix("/njump/", http.FileServer(http.FS(static))))

	sub := http.NewServeMux()
	sub.HandleFunc("/services/oembed", renderOEmbed)
	sub.HandleFunc("/njump/image/", renderImage)
	sub.HandleFunc("/image/", renderImage)
	sub.HandleFunc("/njump/proxy/", proxy)
	sub.HandleFunc("/proxy/", proxy)
	sub.HandleFunc("/njump/translate", translateHandler)
	sub.HandleFunc("/translate", translateHandler)
	sub.HandleFunc("/robots.txt", renderRobots)
	sub.HandleFunc("/r/", renderRelayPage)
	sub.HandleFunc("/random", redirectToRandom)
	sub.HandleFunc("/e/", redirectFromESlash)
	sub.HandleFunc("/p/", redirectFromPSlash)
	sub.HandleFunc("/favicon.ico", redirectToFavicon)
	sub.HandleFunc("/embed/{code}", renderEmbedjs)
	sub.HandleFunc("/about", renderAbout)
	sub.HandleFunc("/{code}", renderEvent)
	sub.HandleFunc("/{$}", renderHomepage)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		agentBlock(
			loggingMiddleware(
				timeoutMiddleware(
					// queueMiddleware(
					sub.ServeHTTP,
					// ),
				),
			),
		)(w, r)
	})

	corsH := cors.Default()
	corsM := func(next http.HandlerFunc) http.HandlerFunc {
		return corsH.Handler(next).ServeHTTP
	}

	log.Print("listening at http://0.0.0.0:" + s.Port)
	server := &http.Server{Addr: "0.0.0.0:" + s.Port, Handler: corsM(relay.ServeHTTP)}
	go func() {
		if err := server.ListenAndServe(); err != nil {
			log.Error().Err(err).Msg("server error")
		}
	}()

	sc := make(chan os.Signal, 1)
	signal.Notify(sc, os.Interrupt)
	<-sc
	server.Close()
}

func setRelayConfig(relayConfig RelayConfig) {
	if len(relayConfig.RelayListRelays) > 0 {
		sys.RelayListRelays.URLs = relayConfig.RelayListRelays
	}
	if len(relayConfig.Everything) > 0 {
		sys.FallbackRelays.URLs = relayConfig.Everything
	}
	if len(relayConfig.Profiles) > 0 {
		sys.MetadataRelays.URLs = relayConfig.Profiles
		sys.RelayListRelays.URLs = relayConfig.Profiles
		sys.FollowListRelays.URLs = relayConfig.Profiles
	}
	if len(relayConfig.JustIds) > 0 {
		sys.JustIDRelays.URLs = relayConfig.JustIds
	}
}
