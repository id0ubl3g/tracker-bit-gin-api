package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"github.com/id0ubl3g/tracker-bit-gin-api/services"
)

const (
	requestTimeout = 5 * time.Second
	createTimeout  = 30 * time.Second
)

type MonitorHandler struct {
	service *services.MonitorService
}

func NewMonitorHandler(service *services.MonitorService) *MonitorHandler {
	return &MonitorHandler{service: service}
}

func (h *MonitorHandler) List(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	monitors, err := h.service.List(ctx)
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, monitors)
}

func (h *MonitorHandler) Create(c *gin.Context) {
	var input models.CreateMonitorInput
	if err := c.ShouldBindJSON(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "invalid_body", "Corpo da requisição inválido. Envie um JSON válido.", nil)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), createTimeout)
	defer cancel()

	monitor, err := h.service.Create(ctx, input)
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusCreated, monitor)
}

func (h *MonitorHandler) Update(c *gin.Context) {
	var input models.UpdateMonitorInput
	if err := c.ShouldBindJSON(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "invalid_body", "Corpo da requisição inválido. Envie um JSON válido.", nil)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), createTimeout)
	defer cancel()

	monitor, err := h.service.Update(ctx, c.Param("id"), input)
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, monitor)
}

func (h *MonitorHandler) Reorder(c *gin.Context) {
	var input models.ReorderMonitorsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "invalid_body", "Corpo da requisição inválido. Envie um JSON válido.", nil)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	monitors, err := h.service.Reorder(ctx, input.IDs)
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, monitors)
}

func (h *MonitorHandler) Get(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	monitor, err := h.service.Get(ctx, c.Param("id"))
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, monitor)
}

func (h *MonitorHandler) Delete(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	id := c.Param("id")
	if err := h.service.Delete(ctx, id); err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, gin.H{"id": id, "deleted": true})
}

func (h *MonitorHandler) handleError(c *gin.Context, err error) {
	var validationErr *services.ValidationError

	switch {
	case errors.As(err, &validationErr):
		RespondError(c, http.StatusUnprocessableEntity, "validation_error", "Verifique os campos informados.", validationErr.Fields)
	case errors.Is(err, services.ErrMonitorNotFound):
		RespondError(c, http.StatusNotFound, "not_found", "Monitor não encontrado.", nil)
	case errors.Is(err, context.DeadlineExceeded):
		log.Printf("timeout: %v", err)
		RespondError(c, http.StatusGatewayTimeout, "timeout", "O banco de dados demorou para responder.", nil)
	default:
		log.Printf("erro interno: %v", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Erro interno do servidor.", nil)
	}
}
