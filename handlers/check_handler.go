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

type CheckHandler struct {
	service *services.CheckService
}

func NewCheckHandler(service *services.CheckService) *CheckHandler {
	return &CheckHandler{service: service}
}

func (h *CheckHandler) History(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	rangeKey := models.CheckRange(c.DefaultQuery("range", string(models.CheckRange24h)))
	rawFrom, rawTo := c.Query("from"), c.Query("to")

	var history *models.CheckHistory
	var err error
	if rawFrom != "" || rawTo != "" {
		from, fromErr := time.Parse(time.RFC3339, rawFrom)
		to, toErr := time.Parse(time.RFC3339, rawTo)
		if fromErr != nil || toErr != nil {
			RespondError(c, http.StatusBadRequest, "invalid_range", "Informe from e to no formato RFC 3339, ex.: 2026-12-02T00:00:00-03:00.", map[string]string{"from": rawFrom, "to": rawTo})
			return
		}
		history, err = h.service.HistoryBetween(ctx, from, to, c.Query("monitor_id"))
		if errors.Is(err, services.ErrInvalidRange) {
			RespondError(c, http.StatusBadRequest, "invalid_range", "O fim deve ser depois do início, com no máximo 31 dias entre eles.", map[string]string{"from": rawFrom, "to": rawTo})
			return
		}
	} else {
		history, err = h.service.History(ctx, rangeKey, c.Query("monitor_id"))
	}
	switch {
	case errors.Is(err, services.ErrInvalidRange):
		RespondError(c, http.StatusBadRequest, "invalid_range", "Período inválido. Use 1h, 6h, 24h, 7d, 30d, 2m, 3m, 4m, 5m ou 6m.", map[string]string{"range": string(rangeKey)})
	case errors.Is(err, context.DeadlineExceeded):
		RespondError(c, http.StatusGatewayTimeout, "timeout", "O banco de dados demorou para responder.", nil)
	case err != nil:
		log.Printf("erro interno: %v", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Erro interno do servidor.", nil)
	default:
		respondData(c, http.StatusOK, history)
	}
}
