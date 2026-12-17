package harness

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	core "github.com/i-execute/GTG/core"
	"net/http"
	"os"
	"runtime"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/i-execute/GTG/botapi"
	gtgruntime "github.com/i-execute/GTG/runtime"
	"github.com/i-execute/GTG/schema"
	"github.com/i-execute/GTG/tlpack"
	"golang.org/x/sys/cpu"
)

func percentileMs(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return float64(sorted[idx].Nanoseconds()) / 1e6
}

func resetServer(baseURL string) {
	resp, err := http.Post(baseURL+"/reset", "application/json", nil)
	if err == nil {
		_ = resp.Body.Close()
	}
}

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

func hardwareMeta() (string, string) {
	return core.Kernel(), fmt.Sprintf("aes=%t avx2=%t avx512vaes=%t", cpu.X86.HasAES, cpu.X86.HasAVX2, cpu.X86.HasAVX512VAES)
}

func runBotAPI(baseURL string, mode string) map[string]any {
	tr := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 128,
		IdleConnTimeout:     60 * time.Second,
	}
	hc := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	bot, err := botapi.New("123456:BENCHTOKEN", botapi.WithBaseURL(baseURL), botapi.WithHTTPClient(hc), botapi.WithRetry(0, 0))
	if err != nil {
		panic(err)
	}
	ctx := context.Background()

	if mode == "cold" {
		t0 := time.Now()
		if _, err := bot.Call(ctx, "getMe", nil); err != nil {
			panic(err)
		}
		return map[string]any{
			"cold_getme_ms": float64(time.Since(t0).Nanoseconds()) / 1e6,
			"peak_rss_mib":  peakRSSMiB(),
		}
	}

	send := func(ctx context.Context, params botapi.Params) error {
		result, err := bot.Call(ctx, "sendMessage", params)
		if err != nil || mode != "botapi-typed" {
			return err
		}
		var message botapi.Message
		if err := result.Decode(&message); err != nil {
			return err
		}
		if message.MessageID <= 0 {
			return fmt.Errorf("invalid sendMessage result")
		}
		return nil
	}

	// 1. Sequential sendMessage (50 warmup + 500 timed)
	const seqN = 500
	for i := 0; i < 50; i++ {
		if err := send(ctx, botapi.Params{"chat_id": int64(424242), "text": profileText(i)}); err != nil {
			panic(err)
		}
	}
	latSeq := make([]time.Duration, seqN)
	tSeqStart := time.Now()
	for i := 0; i < seqN; i++ {
		t0 := time.Now()
		if err := send(ctx, botapi.Params{"chat_id": int64(424242), "text": profileText(i)}); err != nil {
			panic(err)
		}
		latSeq[i] = time.Since(t0)
	}
	seqElapsed := time.Since(tSeqStart)
	sort.Slice(latSeq, func(i, j int) bool { return latSeq[i] < latSeq[j] })

	// 2. Concurrent sendMessage (32 workers, 2000 total)
	const concWorkers = 32
	const concTotal = 2000
	latConc := make([]time.Duration, concTotal)
	var idx atomic.Int64
	var wg sync.WaitGroup
	tConcStart := time.Now()
	for w := 0; w < concWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(idx.Add(1) - 1)
				if i >= concTotal {
					return
				}
				t0 := time.Now()
				if err := send(ctx, botapi.Params{"chat_id": int64(424242), "text": profileText(i)}); err != nil {
					panic(err)
				}
				latConc[i] = time.Since(t0)
			}
		}()
	}
	wg.Wait()
	concElapsed := time.Since(tConcStart)
	sort.Slice(latConc, func(i, j int) bool { return latConc[i] < latConc[j] })

	// 3. End-to-End getUpdates (1000 updates in batches of 100) -> GTG runtime.Router -> sendMessage reply
	resetServer(baseURL)
	router := gtgruntime.NewRouter()
	dispCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var handled atomic.Int64
	_, err = router.Handle(0, 0, func(ctx context.Context, upd gtgruntime.Update) error {
		msg := upd.PrimaryMessage()
		if msg == nil {
			return nil
		}
		if err := send(ctx, botapi.Params{"chat_id": msg.Chat.ID, "text": msg.Text.String()}); err != nil {
			return err
		}
		if handled.Add(1) >= 1000 {
			cancel()
		}
		return nil
	}, gtgruntime.Type(gtgruntime.KindMessage))
	if err != nil {
		panic(err)
	}
	rc, err := gtgruntime.NewClient(
		gtgruntime.WithTransport(gtgruntime.TransportBotAPI),
		gtgruntime.WithBotAPI(bot),
		gtgruntime.WithRouter(router),
		gtgruntime.WithPolling(0, time.Second),
	)
	if err != nil {
		panic(err)
	}
	tDispStart := time.Now()
	if err := rc.Run(dispCtx); err != nil && !errors.Is(err, context.Canceled) {
		panic(err)
	}
	dispElapsed := time.Since(tDispStart)

	return map[string]any{
		"library":      fmt.Sprintf("GTG (%s %s/%s)", runtime.Version(), runtime.GOOS, runtime.GOARCH),
		"mode":         mode,
		"traffic":      "5 text profiles (2B/23B/64B/512B/4096B) cycled per message; input updates carry entities (bold/italic/text_link) on 2 of 5 profiles; end-to-end echoes input to output",
		"seq_n":        seqN,
		"seq_rps":      float64(seqN) / seqElapsed.Seconds(),
		"seq_p50_ms":   percentileMs(latSeq, 0.50),
		"seq_p95_ms":   percentileMs(latSeq, 0.95),
		"seq_p99_ms":   percentileMs(latSeq, 0.99),
		"conc_workers": concWorkers,
		"conc_n":       concTotal,
		"conc_rps":     float64(concTotal) / concElapsed.Seconds(),
		"conc_p50_ms":  percentileMs(latConc, 0.50),
		"conc_p95_ms":  percentileMs(latConc, 0.95),
		"conc_p99_ms":  percentileMs(latConc, 0.99),
		"dispatch_n":   handled.Load(),
		"dispatch_ms":  float64(dispElapsed.Nanoseconds()) / 1e6,
		"dispatch_mps": float64(handled.Load()) / dispElapsed.Seconds(),
		"peak_rss_mib": peakRSSMiB(),
	}
}

func benchMTProtoCrypto(box *core.MTProto, payloadSize int, iters int) map[string]any {
	raw := make([]byte, payloadSize)
	_, _ = rand.Read(raw)
	buf := make([]byte, 0, 24+32+payloadSize+256)

	for i := 0; i < 10; i++ {
		pkt := buf[:24+32+payloadSize]
		copy(pkt[24+32:], raw)
		sealed, err := box.SealInPlace(pkt, core.ClientToServer)
		if err != nil {
			panic(err)
		}
		if _, err := box.OpenInPlace(sealed, core.ClientToServer); err != nil {
			panic(err)
		}
	}

	t0 := time.Now()
	for i := 0; i < iters; i++ {
		pkt := buf[:24+32+payloadSize]
		binary.LittleEndian.PutUint64(pkt[24+16:24+24], uint64(i+1)<<32)
		binary.LittleEndian.PutUint32(pkt[24+24:24+28], uint32(2*i+1))
		binary.LittleEndian.PutUint32(pkt[24+28:24+32], uint32(payloadSize))
		copy(pkt[24+32:], raw)
		sealed, err := box.SealInPlace(pkt, core.ClientToServer)
		if err != nil {
			panic(err)
		}
		if _, err := box.OpenInPlace(sealed, core.ClientToServer); err != nil {
			panic(err)
		}
	}
	elapsed := time.Since(t0)
	return map[string]any{
		"payload_bytes": payloadSize,
		"iters":         iters,
		"ops_per_sec":   float64(iters) / elapsed.Seconds(),
		"us_per_op":     float64(elapsed.Nanoseconds()) / float64(iters) / 1e3,
		"mb_per_sec":    (float64(iters) * float64(payloadSize)) / elapsed.Seconds() / (1024 * 1024),
	}
}

// A nil workspace exercises the allocating API. Both modes perform the same
// constructor check and decode every payload inside the measured interval.
type tlWorkspace struct {
	wire  []byte
	arena tlpack.Arena
}

func (w *tlWorkspace) encode(obj *tlpack.Object) []byte {
	var wire []byte
	var err error
	if w == nil {
		wire, err = tlpack.Encode(obj)
	} else {
		wire, err = tlpack.EncodeTo(w.wire[:0], obj)
		w.wire = wire
	}
	if err != nil {
		panic(err)
	}
	return wire
}

func (w *tlWorkspace) decode(reg *tlpack.Registry, wire []byte, limits tlpack.Limits, want *tlpack.Plan) {
	var arena *tlpack.Arena
	if w != nil {
		arena = &w.arena
	}
	obj, unknown, err := tlpack.DecodeWithArena(reg, wire, limits, arena)
	if err != nil {
		panic(err)
	}
	if unknown != nil || obj.Plan() != want {
		panic("unexpected TL constructor")
	}
	if arena != nil {
		arena.Reset()
	}
}

func runMTProto(reuse bool) map[string]any {
	authKey := make([]byte, 256)
	_, _ = rand.Read(authKey)
	box, err := core.NewMTProto(authKey)
	if err != nil {
		panic(err)
	}
	defer box.Destroy()

	c64 := benchMTProtoCrypto(box, 64, 20000)
	c4k := benchMTProtoCrypto(box, 4096, 10000)
	c512k := benchMTProtoCrypto(box, 512*1024, 200)

	tSchema := time.Now()
	reg := schema.BuiltinRegistry()
	schemaLoadMs := float64(time.Since(tSchema).Nanoseconds()) / 1e6

	peerObj, err := reg.Build("inputPeerUser", map[string]tlpack.Value{
		"user_id":     tlpack.VInt64(123456789),
		"access_hash": tlpack.VInt64(987654321012345),
	})
	if err != nil {
		panic(err)
	}
	sendObj, err := reg.Build("messages.sendMessage", map[string]tlpack.Value{
		"peer":      tlpack.VObject(peerObj),
		"message":   tlpack.VString("Hello Telegram benchmark message!"),
		"random_id": tlpack.VInt64(42424242),
	})
	if err != nil {
		panic(err)
	}
	limits := tlpack.DefaultLimits()
	var workspace *tlWorkspace
	mode := "mtproto"
	if reuse {
		mode = "mtproto-reuse"
		workspace = new(tlWorkspace)
	}
	for i := 0; i < 100; i++ {
		wire := workspace.encode(sendObj)
		workspace.decode(reg, wire, limits, sendObj.Plan())
	}
	const tlSendN = 50000
	var beforeSend, afterSend, beforePart, afterPart runtime.MemStats
	if reuse {
		runtime.ReadMemStats(&beforeSend)
	}
	tTLSend := time.Now()
	for i := 0; i < tlSendN; i++ {
		wire := workspace.encode(sendObj)
		workspace.decode(reg, wire, limits, sendObj.Plan())
	}
	tlSendElapsed := time.Since(tTLSend)
	if reuse {
		runtime.ReadMemStats(&afterSend)
	}

	chunk := make([]byte, 512*1024)
	_, _ = rand.Read(chunk)
	partObj, err := reg.Build("upload.saveBigFilePart", map[string]tlpack.Value{
		"file_id":          tlpack.VInt64(777777777),
		"file_part":        tlpack.VInt32(0),
		"file_total_parts": tlpack.VInt32(10),
		"bytes":            tlpack.VBytes(chunk),
	})
	if err != nil {
		panic(err)
	}
	const tlPartN = 2000
	if reuse {
		// Prime the large destination before measuring steady-state reuse.
		workspace.decode(reg, workspace.encode(partObj), limits, partObj.Plan())
		runtime.ReadMemStats(&beforePart)
	}
	tTLPart := time.Now()
	for i := 0; i < tlPartN; i++ {
		wire := workspace.encode(partObj)
		workspace.decode(reg, wire, limits, partObj.Plan())
	}
	tlPartElapsed := time.Since(tTLPart)
	if reuse {
		runtime.ReadMemStats(&afterPart)
	}

	const pipeN = 20000
	pipeBuf := make([]byte, 0, 1024)
	tPipe := time.Now()
	for i := 0; i < pipeN; i++ {
		wire := workspace.encode(sendObj)
		pkt := pipeBuf[:24+32+len(wire)]
		binary.LittleEndian.PutUint64(pkt[24+16:24+24], uint64(i+1)<<32)
		binary.LittleEndian.PutUint32(pkt[24+24:24+28], uint32(2*i+1))
		binary.LittleEndian.PutUint32(pkt[24+28:24+32], uint32(len(wire)))
		copy(pkt[24+32:], wire)
		sealed, err := box.SealInPlace(pkt, core.ClientToServer)
		if err != nil {
			panic(err)
		}
		plain, err := box.OpenInPlace(sealed, core.ClientToServer)
		if err != nil {
			panic(err)
		}
		bodyLen := binary.LittleEndian.Uint32(plain[28:32])
		workspace.decode(reg, plain[32:32+bodyLen], limits, sendObj.Plan())
	}
	pipeElapsed := time.Since(tPipe)

	result := map[string]any{
		"library":           fmt.Sprintf("GTG (%s %s/%s, core + tlpack)", runtime.Version(), runtime.GOOS, runtime.GOARCH),
		"mode":              mode,
		"auth_key":          "fresh random 256-byte key per run (crypto/rand)",
		"schema_compile_ms": schemaLoadMs,
		"crypto_64b":        c64,
		"crypto_4kib":       c4k,
		"crypto_512kib":     c512k,
		"tl_send_ops":       float64(tlSendN) / tlSendElapsed.Seconds(),
		"tl_send_us":        float64(tlSendElapsed.Nanoseconds()) / float64(tlSendN) / 1e3,
		"tl_512kib_ops":     float64(tlPartN) / tlPartElapsed.Seconds(),
		"tl_512kib_mbps":    (float64(tlPartN) * 512.0 / 1024.0) / tlPartElapsed.Seconds(),
		"full_pipeline_ops": float64(pipeN) / pipeElapsed.Seconds(),
		"full_pipeline_us":  float64(pipeElapsed.Nanoseconds()) / float64(pipeN) / 1e3,
		"peak_rss_mib":      peakRSSMiB(),
	}
	if reuse {
		result["tl_send_allocs_per_op"] = float64(afterSend.Mallocs-beforeSend.Mallocs) / tlSendN
		result["tl_512kib_allocs_per_op"] = float64(afterPart.Mallocs-beforePart.Mallocs) / tlPartN
	}
	return result
}

func runIGE() map[string]any {
	key := make([]byte, 32)
	iv := make([]byte, 32)
	_, _ = rand.Read(key)
	_, _ = rand.Read(iv)
	ige, err := core.NewIGE(key)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer ige.Destroy()
	out := map[string]any{"library": "GTG core IGE (go" + runtime.Version()[2:] + " linux/amd64)"}
	for _, sc := range []struct {
		name  string
		size  int
		iters int
	}{{"64b", 64, 20000}, {"4kib", 4096, 10000}, {"512kib", 512 * 1024, 200}} {
		src := make([]byte, sc.size)
		enc := make([]byte, sc.size)
		dec := make([]byte, sc.size)
		_, _ = rand.Read(src)
		start := time.Now()
		for i := 0; i < sc.iters; i++ {
			if err := ige.Encrypt(enc, src, iv); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			if err := ige.Decrypt(dec, enc, iv); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
		}
		el := time.Since(start)
		us := float64(el.Nanoseconds()) / float64(sc.iters) / 1000.0
		out["ige_"+sc.name] = map[string]any{
			"iters": sc.iters, "payload_bytes": sc.size,
			"us_per_op": us, "mb_per_sec": float64(sc.size) / us,
		}
	}
	buf := make([]byte, 1<<20)
	_, _ = rand.Read(buf)
	const shaIters = 512
	start := time.Now()
	for i := 0; i < shaIters; i++ {
		sum := sha256.Sum256(buf)
		_ = sum
	}
	el := time.Since(start)
	out["sha256_mb_per_sec"] = float64(shaIters) / el.Seconds()
	return out
}

var (
	urlFlag        = flag.String("url", "", "mock Bot API base URL")
	cpuProfileFlag = flag.String("cpuprofile", "", "write cpu profile to file")
	memProfileFlag = flag.String("memprofile", "", "write mem profile to file")
)

func runBotAPINetFlow(baseURL string) map[string]any {
	getMe := baseURL + "/botnet/getMe"
	keep := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}}
	doGet := func(target *http.Client) error {
		response, err := target.Get(getMe)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		_, err = io.Copy(io.Discard, response.Body)
		return err
	}
	if err := doGet(keep); err != nil {
		panic(err)
	}
	var burst []time.Duration
	for index := 0; index < 200; index++ {
		start := time.Now()
		if err := doGet(keep); err != nil {
			panic(err)
		}
		burst = append(burst, time.Since(start))
	}
	var reconnect []time.Duration
	for index := 0; index < 20; index++ {
		cold := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		start := time.Now()
		if err := doGet(cold); err != nil {
			panic(err)
		}
		reconnect = append(reconnect, time.Since(start))
	}
	inflightStart := time.Now()
	failures := make(chan error, 32)
	for worker := 0; worker < 32; worker++ {
		go func() { failures <- doGet(keep) }()
	}
	for worker := 0; worker < 32; worker++ {
		if err := <-failures; err != nil {
			panic(err)
		}
	}
	inflightMs := float64(time.Since(inflightStart).Nanoseconds()) / 1e6
	sort.Slice(burst, func(i, j int) bool { return burst[i] < burst[j] })
	sort.Slice(reconnect, func(i, j int) bool { return reconnect[i] < reconnect[j] })
	return map[string]any{
		"scenario": "gtg-botapi-net",
		"rpc_burst_ms": map[string]any{
			"n":      len(burst),
			"median": percentileMs(burst, 0.5),
			"p95":    percentileMs(burst, 0.95),
		},
		"reconnect_first_rpc_ms": map[string]any{
			"median": percentileMs(reconnect, 0.5),
		},
		"inflight_batch_ms": map[string]any{"n": 32, "ms": inflightMs},
	}
}

func RunScenario(mode string) {
	flag.Parse()
	if *urlFlag == "" && (mode == "botapi" || mode == "botapi-typed" || mode == "cold") {
		fmt.Fprintln(os.Stderr, "bench: -url is required for botapi scenarios")
		os.Exit(2)
	}
	if *cpuProfileFlag != "" {
		f, err := os.Create(*cpuProfileFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer pprof.StopCPUProfile()
	}
	var out map[string]any
	switch mode {
	case "botapi", "botapi-typed", "cold":
		out = runBotAPI(*urlFlag, mode)
	case "botapi-net":
		out = runBotAPINetFlow(*urlFlag)
	case "mtproto":
		out = runMTProto(false)
	case "mtproto-reuse":
		out = runMTProto(true)
	case "ige":
		out = runIGE()
	default:
		fmt.Fprintf(os.Stderr, "unknown scenario: %s\n", mode)
		os.Exit(2)
	}
	kern, cpuFlags := hardwareMeta()
	out["kernel"] = kern
	out["cpu"] = cpuFlags
	if *memProfileFlag != "" {
		f, err := os.Create(*memProfileFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
