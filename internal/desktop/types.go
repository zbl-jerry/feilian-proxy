package desktop

import "feilian-proxy/internal/api"

const DefaultImage = "ghcr.io/zbl-jerry/feilian-proxy:3.3.24-slim"

type Ports struct{ SOCKS, HTTP, Admin int }

// Keep the existing flat ports.json layout readable across upgrades.
type settings struct {
	Ports
	Image string `json:"image"`
}

type installSource struct{ deb, image string }

type Snapshot struct {
	DockerEndpoint string
	Container      string
	Image          string
	Status         api.Status
	Nodes          []api.Node
	QR             []byte
	Logs           []string
	Diagnostics    []string
	Ports          Ports
}
