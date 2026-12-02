package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

type HealthHandler struct {
	mongo *mongo.Client
}

func NewHealthHandler(client *mongo.Client) *HealthHandler {
	return &HealthHandler{mongo: client}
}

func (h *HealthHandler) Check(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	status, mongoStatus, httpStatus := "ok", "up", http.StatusOK
	if err := h.mongo.Ping(ctx, nil); err != nil {
		status, mongoStatus, httpStatus = "degraded", "down", http.StatusServiceUnavailable
	}

	respondData(c, httpStatus, gin.H{
		"status":    status,
		"timestamp": time.Now().UTC(),
		"services":  gin.H{"mongodb": mongoStatus},
	})
}
