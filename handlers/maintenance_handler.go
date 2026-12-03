package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/id0ubl3g/tracker-bit-gin-api/models"
	"github.com/id0ubl3g/tracker-bit-gin-api/services"
)

type MaintenanceHandler struct {
	service *services.MaintenanceService
}

func NewMaintenanceHandler(service *services.MaintenanceService) *MaintenanceHandler {
	return &MaintenanceHandler{service: service}
}

func (h *MaintenanceHandler) List(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	list, err := h.service.List(ctx, c.Query("state"), c.Query("monitor_id"))
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, list)
}

func (h *MaintenanceHandler) Create(c *gin.Context) {
	var input models.CreateMaintenanceInput
	if err := c.ShouldBindJSON(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "invalid_body", "Corpo da requisição inválido. Envie um JSON válido, com datas em RFC 3339.", nil)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	maintenance, err := h.service.Create(ctx, input)
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusCreated, maintenance)
}

func (h *MaintenanceHandler) End(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	maintenance, err := h.service.End(ctx, c.Param("id"))
	if err != nil {
		h.handleError(c, err)
		return
	}
	respondData(c, http.StatusOK, maintenance)
}

func (h *MaintenanceHandler) handleError(c *gin.Context, err error) {
	var validationErr *services.ValidationError
	switch {
	case errors.As(err, &validationErr):
		RespondError(c, http.StatusUnprocessableEntity, "validation_error", "Verifique os campos informados.", validationErr.Fields)
	case errors.Is(err, services.ErrMaintenanceNotFound):
		RespondError(c, http.StatusNotFound, "not_found", "Manutenção não encontrada.", nil)
	case errors.Is(err, services.ErrMaintenanceFinished):
		RespondError(c, http.StatusConflict, "already_finished", "Esta manutenção já foi encerrada.", nil)
	case errors.Is(err, context.DeadlineExceeded):
		log.Printf("timeout: %v", err)
		RespondError(c, http.StatusGatewayTimeout, "timeout", "O banco de dados demorou para responder.", nil)
	default:
		log.Printf("erro interno: %v", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Erro interno do servidor.", nil)
	}
}
