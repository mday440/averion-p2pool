// Package xmrig builds XMRig command lines for P2Pool and reads XMRig's
// local HTTP API for hashrate.
package xmrig

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Args returns XMRig arguments to mine into a P2Pool stratum at hostPort.
// apiPort/apiToken expose XMRig's read-only stats on 127.0.0.1 only.
func Args(hostPort, rigName string, threads, apiPort int, apiToken string) []string {
	a := []string{
		"-o", hostPort,
		"-u", "x", // P2Pool pays the wallet configured on the host
		"--rig-id", rigName,
		"--no-color",
		"--http-host", "127.0.0.1",
		"--http-port", strconv.Itoa(apiPort),
		"--http-access-token", apiToken,
		"--print-time", "60",
	}
	if threads > 0 {
		a = append(a, "-t", strconv.Itoa(threads))
	}
	return a
}

type summary struct {
	Hashrate struct {
		Total []*float64 `json:"total"`
	} `json:"hashrate"`
	Results struct {
		SharesGood  int `json:"shares_good"`
		SharesTotal int `json:"shares_total"`
	} `json:"results"`
	Connection struct {
		Pool   string `json:"pool"`
		Uptime int    `json:"uptime"`
	} `json:"connection"`
	CPU struct {
		Brand   string `json:"brand"`
		Threads int    `json:"threads"`
	} `json:"cpu"`
}

// Stats is what a worker reports to the host.
type Stats struct {
	Hashrate    float64 `json:"hashrate"` // H/s, 10s average
	SharesGood  int     `json:"shares_good"`
	SharesTotal int     `json:"shares_total"`
	Connected   bool    `json:"connected"`
	CPU         string  `json:"cpu"`
	Threads     int     `json:"threads"`
}

var client = &http.Client{Timeout: 3 * time.Second}

// Read queries XMRig's API. It returns zero stats (and an error) while XMRig
// is starting or stopped.
func Read(apiPort int, apiToken string) (Stats, error) {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/2/summary", apiPort), nil)
	req.Header.Set("Authorization", "Bearer "+apiToken)
	resp, err := client.Do(req)
	if err != nil {
		return Stats{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Stats{}, fmt.Errorf("xmrig api: %s", resp.Status)
	}
	var s summary
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return Stats{}, err
	}
	out := Stats{
		SharesGood:  s.Results.SharesGood,
		SharesTotal: s.Results.SharesTotal,
		Connected:   s.Connection.Uptime > 0,
		CPU:         s.CPU.Brand,
		Threads:     s.CPU.Threads,
	}
	if len(s.Hashrate.Total) > 0 && s.Hashrate.Total[0] != nil {
		out.Hashrate = *s.Hashrate.Total[0]
	}
	return out, nil
}
