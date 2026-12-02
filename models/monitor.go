package models

import "time"

type MonitorType string

const (
	MonitorTypeHTTP MonitorType = "http"
	MonitorTypeAPI  MonitorType = "api"
	MonitorTypeDNS  MonitorType = "dns"
	MonitorTypeAuto MonitorType = "auto"
)

var MonitorTypes = []MonitorType{MonitorTypeHTTP, MonitorTypeAPI, MonitorTypeDNS}

func (t MonitorType) IsValid() bool {
	for _, valid := range MonitorTypes {
		if t == valid {
			return true
		}
	}
	return false
}

type MonitorStatus string

const (
	MonitorStatusUnknown  MonitorStatus = "unknown"
	MonitorStatusOnline   MonitorStatus = "online"
	MonitorStatusDegraded MonitorStatus = "degraded"
	MonitorStatusOffline  MonitorStatus = "offline"
)

type Monitor struct {
	ID           string        `json:"id" bson:"_id"`
	Name         string        `json:"name" bson:"name"`
	URL          string        `json:"url" bson:"url"`
	Type         MonitorType   `json:"type" bson:"type"`
	Color        string        `json:"color,omitempty" bson:"color,omitempty"`
	Status       MonitorStatus `json:"status" bson:"status"`
	ResponseTime int64         `json:"response_time" bson:"response_time"`
	HasSSL       *bool         `json:"has_ssl,omitempty" bson:"has_ssl,omitempty"`
	StatusCode   int           `json:"status_code,omitempty" bson:"status_code,omitempty"`
	LastError    string        `json:"last_error,omitempty" bson:"last_error,omitempty"`
	LastChecked  *time.Time    `json:"last_checked" bson:"last_checked"`
	CreatedAt    time.Time     `json:"created_at" bson:"created_at"`
}

type CreateMonitorInput struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Type  MonitorType `json:"type"`
	Color string      `json:"color"`
}

type UpdateMonitorInput struct {
	Name  *string      `json:"name"`
	URL   *string      `json:"url"`
	Type  *MonitorType `json:"type"`
	Color *string      `json:"color"`
}
