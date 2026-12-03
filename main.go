package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/id0ubl3g/tracker-bit-gin-api/config"
	"github.com/id0ubl3g/tracker-bit-gin-api/handlers"
	"github.com/id0ubl3g/tracker-bit-gin-api/routes"
	"github.com/id0ubl3g/tracker-bit-gin-api/services"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("trackerbit: %v", err)
	}
}

func run() error {
	cfg := config.Load()
	gin.SetMode(cfg.GinMode)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	mongoClient, err := config.ConnectMongo(connectCtx, cfg.MongoURI)
	if err != nil {
		return err
	}
	defer func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := mongoClient.Disconnect(disconnectCtx); err != nil {
			log.Printf("erro ao desconectar do MongoDB: %v", err)
		}
	}()
	log.Printf("conectado ao MongoDB (banco: %s)", cfg.MongoDatabase)

	db := mongoClient.Database(cfg.MongoDatabase)
	checker := services.NewChecker()
	incidentService := services.NewIncidentService(db)
	checkService := services.NewCheckService(db, incidentService)
	maintenanceService := services.NewMaintenanceService(db)
	if err := maintenanceService.EnsureSchema(connectCtx); err != nil {
		return err
	}
	monitorService := services.NewMonitorService(db, checker, checkService, maintenanceService)
	if err := monitorService.EnsureSchema(connectCtx); err != nil {
		return err
	}
	if err := checkService.EnsureSchema(connectCtx); err != nil {
		return err
	}
	if err := incidentService.EnsureSchema(connectCtx); err != nil {
		return err
	}
	monitors, err := monitorService.List(connectCtx)
	if err != nil {
		return err
	}
	if err := checkService.BackfillFromMonitors(connectCtx, monitors); err != nil {
		return err
	}
	backfillCtx, cancelBackfill := context.WithTimeout(ctx, 5*time.Minute)
	defer cancelBackfill()
	if err := incidentService.BackfillFromChecks(backfillCtx); err != nil {
		return err
	}

	router := routes.Setup(cfg,
		handlers.NewHealthHandler(mongoClient),
		handlers.NewMonitorHandler(monitorService),
		handlers.NewCheckHandler(checkService),
		handlers.NewIncidentHandler(incidentService),
		handlers.NewMaintenanceHandler(maintenanceService),
	)

	server := &http.Server{
		Addr:              ":" + cfg.AppPort,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	schedulerDone := make(chan struct{})
	if cfg.CheckInterval > 0 {
		go func() {
			defer close(schedulerDone)
			connectivity := services.NewConnectivityProbe(cfg.ConnectivityHosts)
			services.NewScheduler(monitorService, checker, checkService, connectivity, cfg.CheckInterval).Run(ctx)
		}()
	} else {
		log.Println("verificação periódica desativada (CHECK_INTERVAL=off)")
		close(schedulerDone)
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("API do TrackerBit ouvindo em http://localhost:%s", cfg.AppPort)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
		close(serverErr)
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		log.Println("encerrando servidor...")
	}

	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = server.Shutdown(shutdownCtx)
	select {
	case <-schedulerDone:
	case <-shutdownCtx.Done():
	}
	return err
}
