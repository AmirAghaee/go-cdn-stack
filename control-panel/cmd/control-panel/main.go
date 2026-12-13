package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	cdnhttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/httpapi"
	cdnmongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/mongostore"
	cdnnats "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/natspublisher"
	fleethttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/certificate/fleet/httpapi"
	dnshttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/dnszone/adapter/in/http"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/edgehealth"
	healthhttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/edgehealth/httpapi"
	healthmongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/edgehealth/mongostore"
	healthnats "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/edgehealth/natshandler"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity"
	identitycli "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity/cli"
	identityhttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity/httpapi"
	identityjwt "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity/jwttoken"
	identitymongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity/mongostore"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/config"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/httpserver"
	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/platform/natsbroker"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func main() {
	cfg := config.Load()
	if len(os.Args) > 1 {
		if os.Args[1] != "create-user" {
			log.Fatalf("unknown command %q", os.Args[1])
		}
		if err := createUser(cfg, os.Args[2:]); err != nil {
			log.Fatalf("create user: %v", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.MongoURI))
	if err != nil {
		log.Fatalf("mongo connect: %v", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		log.Fatalf("mongo ping: %v", err)
	}

	broker, err := natsbroker.New(cfg.NatsURL)
	if err != nil {
		log.Fatalf("messaging connect: %v", err)
	}
	defer broker.Close()

	tokenManager := identityjwt.New(cfg.JWTSecret, cfg.JWTDuration)

	identityService := identity.NewService(identitymongo.New(client.Database(cfg.DB)), tokenManager)
	refreshNotifier := cdnnats.New(broker)
	cdnStore := cdnmongo.New(client.Database(cfg.DB))
	if err := cdnStore.Initialize(ctx); err != nil {
		log.Fatalf("initialize CDN route store: %v", err)
	}
	dnsService, err := configureDNS(ctx, cfg, client.Database(cfg.DB))
	if err != nil {
		log.Fatalf("initialize DNS management: %v", err)
	}
	fleetService, err := configureFleet(ctx, cfg, client.Database(cfg.DB), dnsService, cdnStore, broker)
	if err != nil {
		log.Fatalf("initialize certificate distribution: %v", err)
	}
	var protection cdn.DNSProtection
	if dnsService != nil {
		protection = dnsService
	}
	cdnService := cdn.NewService(cdnStore, refreshNotifier, protection)
	if fleetService != nil {
		dnsService.SetProxy(fleetService, dnsProxyRoutes{cdn: cdnService, fleet: fleetService})
	}
	healthStore := healthmongo.New(client.Database(cfg.DB))
	healthRecorder := edgehealth.NewRecorder(healthStore)
	healthService := edgehealth.NewService(healthStore)

	healthHandler := healthnats.New(broker, healthRecorder)
	if err := healthHandler.Register(); err != nil {
		log.Fatalf("register health subscriber: %v", err)
	}

	adminAuth := identityhttp.Auth(tokenManager)
	edgeAuth := identityhttp.ServiceAuth(cfg.EdgeServiceToken)
	router := httpserver.New(
		identityhttp.New(identityService),
		cdnhttp.New(cdnService),
		adminAuth,
		edgeAuth,
		healthhttp.New(healthService),
	)
	if err := configureCachePurge(ctx, cfg, client.Database(cfg.DB), cdnService, broker,
		router.Group("/api/cdns/:id/cache-purges", adminAuth),
		router.Group("/edge/v1/cache-purges", edgeAuth)); err != nil {
		log.Fatalf("initialize cache purge: %v", err)
	}
	workerContext, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var workers sync.WaitGroup
	if dnsService != nil {
		dnshttp.New(dnsService).Register(router.Group("/api", identityhttp.Auth(tokenManager)))
		workers.Go(func() {
			dnsService.Run(workerContext, 5*time.Second, func(err error) { log.Printf("operation=reconcile_dns error=%q", err) })
		})
	}
	server := &http.Server{Addr: cfg.AppURL, Handler: router, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	serverErrors := make(chan error, 1)
	if fleetService != nil {
		fleethttp.Register(router.Group("/api", identityhttp.Auth(tokenManager)), router.Group("/edge/v1/certificates"), fleetService)
		workers.Go(func() {
			fleetService.Run(workerContext, func(err error) { log.Printf("operation=manage_fleet_certificate error=%q", err) })
		})
	}
	log.Printf("control panel listening on %s", cfg.AppURL)
	go func() { serverErrors <- server.ListenAndServe() }()
	var serveErr error
	select {
	case <-workerContext.Done():
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	}
	stop()
	shutdown, finish := context.WithTimeout(context.Background(), 10*time.Second)
	defer finish()
	if err := server.Shutdown(shutdown); err != nil {
		log.Printf("shut down HTTP server: %v", err)
	}
	workers.Wait()
	if err := client.Disconnect(shutdown); err != nil {
		log.Printf("disconnect MongoDB: %v", err)
	}
	if serveErr != nil {
		broker.Close()
		log.Fatalf("run HTTP server: %v", serveErr)
	}
}

func createUser(cfg *config.Config, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(cfg.MongoURI))
	if err != nil {
		return fmt.Errorf("connect to MongoDB: %w", err)
	}
	defer func() {
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer disconnectCancel()
		if err := client.Disconnect(disconnectCtx); err != nil {
			log.Printf("disconnect MongoDB: %v", err)
		}
	}()

	if err := client.Ping(ctx, nil); err != nil {
		return fmt.Errorf("ping MongoDB: %w", err)
	}
	cancel()

	tokenManager := identityjwt.New(cfg.JWTSecret, cfg.JWTDuration)
	service := identity.NewService(identitymongo.New(client.Database(cfg.DB)), tokenManager)
	if err := identitycli.NewCreateUserCommand(service).Run(context.Background(), args); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("operation timed out")
		}
		return err
	}
	return nil
}
