package routes

import (
	"net/http"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/id0ubl3g/tracker-bit-gin-api/config"
	"github.com/id0ubl3g/tracker-bit-gin-api/handlers"
)

func Setup(cfg config.Config, health *handlers.HealthHandler, monitors *handlers.MonitorHandler, checks *handlers.CheckHandler, incidents *handlers.IncidentHandler, maintenances *handlers.MaintenanceHandler) *gin.Engine {
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.CORSAllowedOrigins,
		AllowMethods:     []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept"},
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	}))

	api := router.Group("/api")
	api.GET("/health", health.Check)

	monitorRoutes := api.Group("/monitors")
	monitorRoutes.GET("", monitors.List)
	monitorRoutes.POST("", monitors.Create)
	monitorRoutes.PUT("/order", monitors.Reorder)
	monitorRoutes.GET("/:id", monitors.Get)
	monitorRoutes.PATCH("/:id", monitors.Update)
	monitorRoutes.DELETE("/:id", monitors.Delete)

	api.GET("/checks", checks.History)
	api.GET("/incidents", incidents.List)
	api.GET("/maintenances", maintenances.List)
	api.POST("/maintenances", maintenances.Create)
	api.POST("/maintenances/:id/end", maintenances.End)

	router.NoRoute(func(c *gin.Context) {
		handlers.RespondError(c, http.StatusNotFound, "route_not_found", "Rota não encontrada.", nil)
	})

	return router
}
