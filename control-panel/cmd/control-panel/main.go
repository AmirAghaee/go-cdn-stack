package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn"
	cdnhttp "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/httpapi"
	cdnmongo "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/mongostore"
	cdnnats "github.com/AmirAghaee/go-cdn-stack/control-panel/internal/cdn/natspublisher"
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
	"github.com/AmirAghaee/go-cdn-stack/pkg/jwt"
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

	tokenManager := identityjwt.New(jwt.NewJWTManager(cfg.JWTSecret, cfg.JWTDuration))

	identityService := identity.NewService(identitymongo.New(client.Database(cfg.DB)), tokenManager)
	refreshNotifier := cdnnats.New(broker)
	cdnService := cdn.NewService(cdnmongo.New(client.Database(cfg.DB)), refreshNotifier)
	healthStore := healthmongo.New(client.Database(cfg.DB))
	healthRecorder := edgehealth.NewRecorder(healthStore)
	healthService := edgehealth.NewService(healthStore)

	healthHandler := healthnats.New(broker, healthRecorder)
	if err := healthHandler.Register(); err != nil {
		log.Fatalf("register health subscriber: %v", err)
	}

	router := httpserver.New(
		identityhttp.New(identityService),
		cdnhttp.New(cdnService),
		identityhttp.Auth(tokenManager),
		identityhttp.ServiceAuth(cfg.EdgeServiceToken),
		healthhttp.New(healthService),
	)

	log.Printf("control panel listening on %s", cfg.AppURL)
	if err := router.Run(cfg.AppURL); err != nil {
		log.Fatalf("run HTTP server: %v", err)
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

	tokenManager := identityjwt.New(jwt.NewJWTManager(cfg.JWTSecret, cfg.JWTDuration))
	service := identity.NewService(identitymongo.New(client.Database(cfg.DB)), tokenManager)
	if err := identitycli.NewCreateUserCommand(service).Run(context.Background(), args); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("operation timed out")
		}
		return err
	}
	return nil
}
