// Command kspcam runs the ksp-camera-auto web tool: a single static binary that
// serves a web UI (default :2028) for bulk-configuring Hikvision and
// Dahua/KBVision IP cameras.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/importer"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/redbida"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/server"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
)

// version is set at build time via -ldflags.
var version = "dev"

func main() {
	configPath := flag.String("config", "config.yaml", "path to config file")
	addr := flag.String("addr", "", "override listen address (e.g. :2028)")
	showVersion := flag.Bool("version", false, "print version and exit")
	hashPassword := flag.String("hash-password", "", "print a bcrypt hash for the given web-login password and exit")
	importShinobi := flag.String("import-shinobi", "", "import cameras from a Shinobi monitors JSON file into the cameras file, then exit")
	importHikPort := flag.Int("import-hik-port", 80, "config port assigned to imported Hikvision cameras (LAN ISAPI = 80)")
	importDahuaPort := flag.Int("import-dahua-port", 37777, "config port assigned to imported Dahua cameras")
	mcpMode := flag.Bool("mcp", false, "Start MCP (Model Context Protocol) server over Stdio")
	flag.Parse()

	if *showVersion {
		log.Printf("kspcam %s", version)
		return
	}
	if *mcpMode {
		log.SetOutput(os.Stderr)
		cfg, err := config.Load(*configPath)
		if err != nil {
			log.Fatalf("config: %v", err)
		}
		proxy.SetGlobal(cfg.Proxy.ToProxyConfig())
		inv, err := config.LoadInventory(cfg.CamerasFile)
		if err != nil {
			log.Fatalf("inventory: %v", err)
		}

		var sc *shinobi.Client
		if cfg.Shinobi.APIURL != "" && cfg.Shinobi.APIKey != "" {
			sc = shinobi.NewClient(cfg.Shinobi.APIURL, cfg.Shinobi.APIKey, cfg.Shinobi.GroupKey)
		}

		var rSvc *redbida.Service
		if cfg.Redbida.Enabled {
			broker := redbida.NewMQTTBroker(redbida.MQTTOptions{
				Host: cfg.Redbida.BrokerHost, Port: cfg.Redbida.BrokerPort,
				ReadTopic: cfg.Redbida.ReadTopic, ReadAckTopic: cfg.Redbida.ReadAckTopic,
				WriteTopic: cfg.Redbida.WriteTopic, WriteAckTopic: cfg.Redbida.WriteAckTopic,
				Timeout: time.Duration(cfg.Redbida.TimeoutSeconds) * time.Second,
			})
			rSvc = redbida.NewService(broker, redbida.NewCatalog(cfg.Redbida.KeyDir), cfg.Redbida.MaxBatchKeys)
		}

		mcpServer := mcp.NewServer(&cfg, inv, sc, rSvc)
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()

		if err := mcpServer.RunStdio(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Fatalf("mcp stdio: %v", err)
		}
		return
	}
	if *hashPassword != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(*hashPassword), bcrypt.DefaultCost)
		if err != nil {
			log.Fatalf("hash: %v", err)
		}
		fmt.Println(string(h))
		return
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	proxy.SetGlobal(cfg.Proxy.ToProxyConfig())
	if *addr != "" {
		cfg.Server.Addr = *addr
	}

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		log.Fatalf("inventory: %v", err)
	}

	if *importShinobi != "" {
		data, err := os.ReadFile(*importShinobi)
		if err != nil {
			log.Fatalf("read shinobi json: %v", err)
		}
		res, err := importer.ParseShinobi(data, *importHikPort, *importDahuaPort)
		if err != nil {
			log.Fatalf("import shinobi: %v", err)
		}
		n := 0
		for _, d := range res.Devices {
			// Preserve an already-linked camera's NVR-fallback fields so
			// re-importing from Shinobi (every deploy) doesn't wipe the NVR
			// channel link and leave the camera pointing at its own dead port.
			if ex, ok := inv.Get(d.ID); ok {
				d.NVRWatchdog, d.NVRSyncTimeFromHost = ex.NVRWatchdog, ex.NVRSyncTimeFromHost
				d.SerialNumber = ex.SerialNumber
				d.Proxy = ex.Proxy
				if ex.NVRID != "" {
					d.NVRID, d.NVRChannel, d.NVRName, d.NoStorage = ex.NVRID, ex.NVRChannel, ex.NVRName, ex.NoStorage
				}
				// Keep a runtime-discovered config port (e.g. a KBVision box
				// answering DVRIP on 8888 instead of 37777) — the import only
				// assigns the blind vendor default, which is what was wrong.
				if d.Vendor == config.VendorDahua && d.Port == *importDahuaPort && ex.Port != d.Port {
					d.Port = ex.Port
				}
			}
			if err := inv.Upsert(d); err == nil {
				n++
			}
		}
		log.Printf("imported %d cameras (skipped %d) into %s", n, res.Skipped, cfg.CamerasFile)
		return
	}

	srv, err := server.New(cfg, inv)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	defer srv.Close()

	httpSrv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("kspcam %s listening on %s (login: %s)", version, cfg.Server.Addr, cfg.Server.Username)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	// Graceful shutdown on SIGINT/SIGTERM.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Println("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
