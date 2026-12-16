package desktop

import "feilian-proxy/internal/api"

type Ports struct{ SOCKS, HTTP, Admin int }

// Keep the existing flat ports.json layout readable across upgrades.
type settings struct {
	Ports
	Image string `json:"image,omitempty"`
}

type installSource struct{ deb, image string }

type Snapshot struct {
	Container   string
	Image       string
	Status      api.Status
	Nodes       []api.Node
	QR          []byte
	Logs        []string
	Diagnostics []string
	Ports       Ports
}
