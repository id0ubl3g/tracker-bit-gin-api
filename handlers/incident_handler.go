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

type IncidentHandler struct {
	service *services.IncidentService
}

func NewIncidentHandler(service *services.IncidentService) *IncidentHandler {
	return &IncidentHandler{service: service}
}

func (h *IncidentHandler) List(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), requestTimeout)
	defer cancel()

	state := models.IncidentStateFilter(c.Query("state"))
	if state != models.IncidentStateAll && state != models.IncidentStateOpen && state != models.IncidentStateResolved {
		RespondError(c, http.StatusBadRequest, "invalid_state", "Estado inválido. Use open ou resolved.", map[string]string{"state": string(state)})
		return
	}

	rangeKey := models.CheckRange(c.DefaultQuery("range", string(models.CheckRange7d)))
	rawFrom, rawTo := c.Query("from"), c.Query("to")
	monitorID := c.Query("monitor_id")

	var list *models.IncidentList
	var err error
	if rawFrom != "" || rawTo != "" {
		from, fromErr := time.Parse(time.RFC3339, rawFrom)
		to, toErr := time.Parse(time.RFC3339, rawTo)
		if fromErr != nil || toErr != nil {
			RespondError(c, http.StatusBadRequest, "invalid_range", "Informe from e to no formato RFC 3339, ex.: 2026-12-02T00:00:00-03:00.", map[string]string{"from": rawFrom, "to": rawTo})
			return
		}
		list, err = h.service.ListBetween(ctx, from, to, monitorID, state)
		if errors.Is(err, services.ErrInvalidRange) {
			RespondError(c, http.StatusBadRequest, "invalid_range", "O fim deve ser depois do início, com no máximo 31 dias entre eles.", map[string]string{"from": rawFrom, "to": rawTo})
			return
		}
	} else {
		list, err = h.service.List(ctx, rangeKey, monitorID, state)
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
		respondData(c, http.StatusOK, list)
	}
}
