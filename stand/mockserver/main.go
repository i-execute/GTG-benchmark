package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

const totalUpdates = 1000
const batchSize = 100

var (
	meResp      = []byte(`{"ok":true,"result":{"id":123456789,"is_bot":true,"first_name":"BenchBot","username":"bench_bot","can_join_groups":true,"can_read_all_group_messages":false,"supports_inline_queries":false,"can_connect_to_business":false,"has_main_web_app":false,"supports_guest_queries":false,"needs_inline_query_location":false,"has_topics_enabled":false,"allows_users_to_create_topics":false,"has_topic_sidebar":false,"can_manage_bots":false,"supports_join_request_queries":false}}`)
	emptyUpd    = []byte(`{"ok":true,"result":[]}`)
	okResp      = []byte(`{"ok":true,"result":true}`)
	batches     [][]byte
	msgCounter  atomic.Int64
	servedCount atomic.Int64
)

func profileText(i int) string {
	head := fmt.Sprintf("msg-%06d-", i)
	switch i % 5 {
	case 0:
		return "ok"
	case 1:
		return "hello benchmark message"
	case 2:
		return head + strings.Repeat("x", 54)
	case 3:
		return head + strings.Repeat("x", 502)
	default:
		return head + strings.Repeat("x", 4086)
	}
}

const profileEntities = `,"entities":[{"type":"bold","offset":0,"length":6},{"type":"italic","offset":7,"length":6},{"type":"text_link","offset":14,"length":4,"url":"https://t.me/bench"}]`

func profileEntitiesFor(i int) string {
	if i%5 == 2 || i%5 == 4 {
		return profileEntities
	}
	return ""
}

func buildBatches() {
	numBatches := totalUpdates / batchSize
	batches = make([][]byte, numBatches)
	for b := 0; b < numBatches; b++ {
		var sb strings.Builder
		sb.WriteString(`{"ok":true,"result":[`)
		for i := 0; i < batchSize; i++ {
			id := b*batchSize + i + 1
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb,
				`{"update_id":%d,"message":{"message_id":%d,"date":1700000000,"chat":{"id":424242,"type":"private","first_name":"BenchUser","username":"bench_user"},"from":{"id":424242,"is_bot":false,"first_name":"BenchUser","username":"bench_user"},"text":"%s"%s}}`,
				id, id, profileText(id), profileEntitiesFor(id),
			)
		}
		sb.WriteString(`]}`)
		batches[b] = []byte(sb.String())
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	flag.Parse()
	buildBatches()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/reset", func(w http.ResponseWriter, r *http.Request) {
		servedCount.Store(0)
		msgCounter.Store(0)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(okResp)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Drain body cleanly so HTTP/1.1 Keep-Alive reuses connections cleanly.
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		idx := strings.LastIndexByte(p, '/')
		method := p
		if idx >= 0 {
			method = p[idx+1:]
		}
		switch strings.ToLower(method) {
		case "getme":
			_, _ = w.Write(meResp)
		case "sendmessage":
			id := msgCounter.Add(1)
			resp := `{"ok":true,"result":{"message_id":` + strconv.FormatInt(id, 10) + `,"date":1700000000,"chat":{"id":424242,"type":"private","first_name":"BenchUser"},"from":{"id":123456789,"is_bot":true,"first_name":"BenchBot","username":"bench_bot"},"text":"ok"}}`
			_, _ = w.Write([]byte(resp))
		case "getupdates":
			offset := 0
			if q := r.URL.Query().Get("offset"); q != "" {
				offset, _ = strconv.Atoi(q)
			} else if len(body) > 0 {
				var m map[string]any
				if json.Unmarshal(body, &m) == nil {
					if v, ok := m["offset"].(float64); ok {
						offset = int(v)
					}
				}
			}
			var batchIdx int
			if offset <= 1 {
				batchIdx = int(servedCount.Add(1) - 1)
			} else {
				batchIdx = (offset - 1) / batchSize
			}
			if batchIdx < 0 || batchIdx >= len(batches) {
				_, _ = w.Write(emptyUpd)
				return
			}
			_, _ = w.Write(batches[batchIdx])
		case "deletewebhook":
			_, _ = w.Write(okResp)
		default:
			_, _ = w.Write(okResp)
		}
	})

	fmt.Printf("READY http://%s\n", ln.Addr().String())
	_ = os.Stdout.Sync()
	if err := http.Serve(ln, mux); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
