package handlers

import "github.com/gin-gonic/gin"

type successResponse struct {
	Data any `json:"data"`
}

type errorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details map[string]string `json:"details,omitempty"`
}

type errorResponse struct {
	Error errorBody `json:"error"`
}

func respondData(c *gin.Context, status int, data any) {
	c.JSON(status, successResponse{Data: data})
}

func RespondError(c *gin.Context, status int, code, message string, details map[string]string) {
	c.AbortWithStatusJSON(status, errorResponse{Error: errorBody{Code: code, Message: message, Details: details}})
}
