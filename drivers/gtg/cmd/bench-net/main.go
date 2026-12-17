package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/i-execute/GTG/client"
	"github.com/i-execute/GTG/session"
	"github.com/i-execute/GTG/tl"
)

func percentileMs(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(float64(len(sorted)-1) * p)
	return float64(sorted[index].Nanoseconds()) / 1e6
}

func medianMs(samples []time.Duration) float64 {
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return percentileMs(sorted, 0.5)
}

func envValue(name string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return ""
}

func botToken() string {
	if value := envValue("GTG_BOT_TOKEN"); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".gtg", "gtg-live-bot.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func endpoint() (string, int) {
	dcs := session.ProductionDCs()
	for _, dc := range dcs {
		if dc.ID == 2 {
			return fmt.Sprintf("%s:%d", dc.Address, dc.Port), int(dc.ID)
		}
	}
	if len(dcs) > 0 {
		return fmt.Sprintf("%s:%d", dcs[0].Address, dcs[0].Port), int(dcs[0].ID)
	}
	return "", 0
}

func firstRPC(ctx context.Context, connection *client.Client) error {
	_, err := connection.Call(ctx, tl.Dynamic{Name: "users.getUsers", Fields: map[string]any{
		"id": []any{tl.Dynamic{Name: "inputUserSelf", Fields: map[string]any{}}},
	}})
	return err
}

func authorize(ctx context.Context, connection *client.Client, token, apiHash string, apiID int) error {
	_, err := connection.Call(ctx, tl.Dynamic{Name: "auth.importBotAuthorization", Fields: map[string]any{
		"flags":          int32(0),
		"api_id":         int32(apiID),
		"api_hash":       apiHash,
		"bot_auth_token": token,
	}})
	return err
}

func dial(ctx context.Context, key client.AuthKeyResult, apiID int, apiHash []byte) (*client.Client, error) {
	return client.Dial(ctx, client.Config{
		UpdateBuffer:  1024,
		Endpoint:      key.Endpoint,
		Transport:     key.Transport,
		AuthKey:       key.AuthKey,
		ServerSalt:    key.ServerSalt,
		TimeOffset:    key.TimeOffset,
		APIID:         apiID,
		APIHash:       apiHash,
		DeviceModel:   "bench-net",
		SystemVersion: "linux",
		AppVersion:    "0.0.2",
		DC:            key.DC,
	})
}

func main() {
	token := botToken()
	apiID := 0
	fmt.Sscanf(envValue("GTG_API_ID"), "%d", &apiID)
	apiHash := envValue("GTG_API_HASH")
	address, dc := endpoint()
	if token == "" || apiID <= 0 || apiHash == "" || address == "" {
		out := map[string]any{"scenario": "gtg-net", "skipped": "missing GTG_BOT_TOKEN / GTG_API_ID / GTG_API_HASH or DC list"}
		_ = json.NewEncoder(os.Stdout).Encode(out)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	const freshSamples = 5
	var handshake, freshTotal, firstRPCms []time.Duration
	var key client.AuthKeyResult
	for sample := 0; sample < freshSamples; sample++ {
		start := time.Now()
		fresh, err := client.CreateAuthKey(ctx, address, client.Intermediate, false, dc)
		if err != nil {
			panic(err)
		}
		mid := time.Now()
		connection, err := dial(ctx, fresh, apiID, []byte(apiHash))
		if err != nil {
			fresh.Clear()
			panic(err)
		}
		if err := authorize(ctx, connection, token, apiHash, apiID); err != nil {
			_ = connection.Close()
			fresh.Clear()
			panic(err)
		}
		if err := firstRPC(ctx, connection); err != nil {
			_ = connection.Close()
			fresh.Clear()
			panic(err)
		}
		end := time.Now()
		handshake = append(handshake, mid.Sub(start))
		firstRPCms = append(firstRPCms, end.Sub(mid))
		freshTotal = append(freshTotal, end.Sub(start))
		_ = connection.Close()
		key.Clear()
		key = fresh
	}

	connection, err := dial(ctx, key, apiID, []byte(apiHash))
	if err != nil {
		panic(err)
	}
	_ = authorize(ctx, connection, token, apiHash, apiID)
	const burstN = 100
	var burst []time.Duration
	for index := 0; index < burstN; index++ {
		start := time.Now()
		if err := firstRPC(ctx, connection); err != nil {
			panic(err)
		}
		burst = append(burst, time.Since(start))
	}
	sortedBurst := append([]time.Duration(nil), burst...)
	sort.Slice(sortedBurst, func(i, j int) bool { return sortedBurst[i] < sortedBurst[j] })

	const reconnectSamples = 5
	var reconnect []time.Duration
	for sample := 0; sample < reconnectSamples; sample++ {
		_ = connection.Close()
		start := time.Now()
		connection, err = dial(ctx, key, apiID, []byte(apiHash))
		if err != nil {
			panic(err)
		}
		if err := firstRPC(ctx, connection); err != nil {
			_ = authorize(ctx, connection, token, apiHash, apiID)
			if err = firstRPC(ctx, connection); err != nil {
				panic(err)
			}
		}
		reconnect = append(reconnect, time.Since(start))
	}

	const inFlight = 32
	inflightStart := time.Now()
	failures := make(chan error, inFlight)
	for worker := 0; worker < inFlight; worker++ {
		go func() {
			failures <- firstRPC(ctx, connection)
		}()
	}
	for worker := 0; worker < inFlight; worker++ {
		if err := <-failures; err != nil {
			panic(err)
		}
	}
	inflightBatch := time.Since(inflightStart)
	_ = connection.Close()
	key.Clear()

	hardware := "unknown"
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					hardware = strings.TrimSpace(parts[1])
				}
				break
			}
		}
	}

	out := map[string]any{
		"scenario":  "gtg-net",
		"library":   "GTG netflow " + time.Now().UTC().Format("2006-01-02"),
		"hardware":  hardware,
		"samples":   freshSamples,
		"handshake_ms": map[string]any{
			"median": medianMs(handshake),
		},
		"connect_auth_first_rpc_ms": map[string]any{
			"median": medianMs(firstRPCms),
		},
		"fresh_total_ms": map[string]any{
			"median": medianMs(freshTotal),
		},
		"rpc_burst_ms": map[string]any{
			"n":      burstN,
			"median": percentileMs(sortedBurst, 0.5),
			"p95":    percentileMs(sortedBurst, 0.95),
		},
		"reconnect_first_rpc_ms": map[string]any{
			"median": medianMs(reconnect),
		},
		"inflight_batch_ms": map[string]any{
			"n": inFlight,
			"ms": float64(inflightBatch.Nanoseconds()) / 1e6,
		},
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}
