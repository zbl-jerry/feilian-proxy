package api

import "errors"

const Version = "0.1.2"

var ErrLoginRequired = errors.New("请先登录飞连")

type Node struct {
	ID    int32  `json:"id"`
	Name  string `json:"name"`
	Mode  string `json:"mode"`
	Delay int32  `json:"delay"`
}

type VPN struct {
	Status    string `json:"status"`
	Node      string `json:"node"`
	Mode      string `json:"mode"`
	UpSpeed   string `json:"upSpeed"`
	DownSpeed string `json:"downSpeed"`
}

type Config struct {
	Watchdog bool   `json:"watchdog"`
	CheckURL string `json:"checkURL"`
	Interval int    `json:"interval"`
	Node     Node   `json:"node"`
}

type Status struct {
	VPN              VPN    `json:"vpn"`
	Config           Config `json:"config"`
	Login            string `json:"login"`
	Service          string `json:"service"`
	Health           string `json:"health"`
	Message          string `json:"message"`
	Version          string `json:"version"`
	DesiredConnected bool   `json:"desiredConnected"`
	Recovering       bool   `json:"recovering,omitempty"`
	LatencyMS        int64  `json:"latencyMs"`
	Connections      int64  `json:"connections"`
	BytesIn          int64  `json:"bytesIn"`
	BytesOut         int64  `json:"bytesOut"`
	Restarts         int    `json:"restarts"`
}
