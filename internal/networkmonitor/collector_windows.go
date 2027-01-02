//go:build windows

package networkmonitor

import (
	"bufio"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/tekert/goetw/etw"
)

const (
	networkCollectorPipe          = `\\.\pipe\FancunNetworkCollector.v1`
	networkCollectorSDDL          = `D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;AU)`
	collectorSessionName          = "FancunNetworkMonitor"
	collectorMissingBackoff       = 5 * time.Second
	collectorMaxResponseBytes     = 4 * 1024 * 1024
	collectorMinFlushInterval     = 500 * time.Millisecond
	collectorMaxConcurrentClients = 16
)

type collectorRequest struct {
	Version int    `json:"version"`
	Command string `json:"command"`
}

type etwPropCache struct {
	sizeName string
	pidName  string
}

type kernelNetworkCollector struct {
	accumulator   *trafficAccumulator
	session       *etw.RealTimeSession
	consumer      *etw.Consumer
	propMu        sync.RWMutex
	propNames     map[uint16]etwPropCache
	flushMu       sync.Mutex
	lastFlushAt   time.Time
	flushInterval time.Duration
	flushFn       func() error
}

var (
	collectorClientMu      sync.Mutex
	collectorClientConn    net.Conn
	collectorClientReader  *bufio.Reader
	collectorMissingUntil  time.Time
	collectorMissingErrStr string
)

func RunCollector(ctx context.Context) error {
	collector, err := startKernelNetworkCollector(ctx)
	if err != nil {
		return err
	}
	defer collector.stop()

	listener, err := winio.ListenPipe(networkCollectorPipe, &winio.PipeConfig{
		SecurityDescriptor: networkCollectorSDDL,
		InputBufferSize:    1024,
		OutputBufferSize:   64 * 1024,
	})
	if err != nil {
		return fmt.Errorf("启动进程网络通信: %w", err)
	}
	defer listener.Close()
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()

	clientSem := make(chan struct{}, collectorMaxConcurrentClients)
	for {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			if ctx.Err() != nil || errors.Is(acceptErr, net.ErrClosed) {
				return nil
			}
			return acceptErr
		}
		select {
		case clientSem <- struct{}{}:
			go func(conn net.Conn) {
				defer func() { <-clientSem }()
				collector.handle(conn)
			}(connection)
		default:
			_ = connection.SetDeadline(time.Now().Add(500 * time.Millisecond))
			writeCollectorFrame(connection, privilegedTrafficSnapshot{LastError: "进程网络采集连接数已达上限"})
			_ = connection.Close()
		}
	}
}

func startKernelNetworkCollector(ctx context.Context) (*kernelNetworkCollector, error) {
	collector := &kernelNetworkCollector{
		accumulator:   newTrafficAccumulator(),
		propNames:     make(map[uint16]etwPropCache, 16),
		flushInterval: collectorMinFlushInterval,
	}
	provider := etw.Provider{
		GUID:            *etw.MustParseGUID("{7DD42A49-5329-4832-8DFD-43D979153A88}"),
		Name:            "Microsoft-Windows-Kernel-Network",
		EnableLevel:     4,
		MatchAnyKeyword: 0x30,
	}

	// Reclaim any stale orphaned ETW session left behind by a previously crashed process.
	_ = etw.StopSession(collectorSessionName)

	var enableErr error
	for attempt := 0; attempt < 2; attempt++ {
		collector.session = etw.NewRealTimeSession(collectorSessionName)
		enableErr = collector.session.EnableProvider(provider)
		if enableErr == nil {
			break
		}
		_ = collector.session.Stop()
		_ = etw.StopSession(collectorSessionName)
	}
	if enableErr != nil {
		return nil, fmt.Errorf("启动 Windows 进程网络跟踪: %w", enableErr)
	}
	collector.flushFn = collector.session.Flush

	collector.consumer = etw.NewConsumer(ctx).FromSessions(collector.session)
	collector.consumer.EventCallback = func(event *etw.EventRecordHelper) error {
		collector.consume(event)
		return nil
	}
	if err := collector.consumer.Start(); err != nil {
		_ = collector.session.Stop()
		return nil, fmt.Errorf("读取 Windows 进程网络事件: %w", err)
	}
	return collector, nil
}

func (c *kernelNetworkCollector) maybeFlush(now time.Time) error {
	fn := c.flushFn
	if fn == nil && c.session != nil {
		fn = c.session.Flush
	}
	if fn == nil {
		return nil
	}
	interval := c.flushInterval
	if interval <= 0 {
		interval = collectorMinFlushInterval
	}
	c.flushMu.Lock()
	defer c.flushMu.Unlock()
	if !c.lastFlushAt.IsZero() && now.Sub(c.lastFlushAt) < interval {
		return nil
	}
	if err := fn(); err != nil {
		return err
	}
	c.lastFlushAt = now
	return nil
}

func (c *kernelNetworkCollector) consume(event *etw.EventRecordHelper) {
	if event == nil || event.EventRec == nil {
		return
	}
	eventID := event.EventRec.EventHeader.EventDescriptor.Id
	if networkEventDirection(eventID) == 0 {
		return
	}
	c.propMu.RLock()
	cached, hasCached := c.propNames[eventID]
	c.propMu.RUnlock()

	var size uint64
	var ok bool
	if hasCached && cached.sizeName != "" {
		if v, err := event.GetPropertyUint(cached.sizeName); err == nil {
			size, ok = v, true
		}
	}
	if !ok {
		var name string
		size, name, ok = firstEventUintNamed(event, "size", "Size", "TransferSize")
		if ok {
			c.propMu.Lock()
			entry := c.propNames[eventID]
			entry.sizeName = name
			c.propNames[eventID] = entry
			c.propMu.Unlock()
		}
	}
	if !ok || size == 0 {
		return
	}

	var pid uint64
	pidOK := false
	if hasCached && cached.pidName != "" {
		if v, err := event.GetPropertyUint(cached.pidName); err == nil {
			pid, pidOK = v, true
		}
	}
	if !pidOK {
		var name string
		pid, name, pidOK = firstEventUintNamed(event, "PID", "Pid", "pid", "ProcessId")
		if pidOK {
			c.propMu.Lock()
			entry := c.propNames[eventID]
			entry.pidName = name
			c.propNames[eventID] = entry
			c.propMu.Unlock()
		}
	}
	if !pidOK {
		pid = uint64(event.EventRec.EventHeader.ProcessId)
	}
	if pid > uint64(^uint32(0)) {
		return
	}
	c.accumulator.record(eventID, uint32(pid), size)
}

func firstEventUintNamed(event *etw.EventRecordHelper, names ...string) (uint64, string, bool) {
	for _, name := range names {
		value, err := event.GetPropertyUint(name)
		if err == nil {
			return value, name, true
		}
	}
	return 0, "", false
}

func (c *kernelNetworkCollector) handle(connection net.Conn) {
	defer connection.Close()
	reader := bufio.NewReaderSize(connection, 1024)
	for {
		_ = connection.SetDeadline(time.Now().Add(30 * time.Second))
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if len(line) == 0 {
				return
			}
		}
		_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
		var request collectorRequest
		if unmarshalErr := jsonv2.Unmarshal(line, &request); unmarshalErr != nil {
			writeCollectorFrame(connection, privilegedTrafficSnapshot{LastError: "无效的进程网络请求"})
			return
		}
		if request.Version != 1 || request.Command != "snapshot" {
			writeCollectorFrame(connection, privilegedTrafficSnapshot{LastError: "不支持的进程网络请求"})
			return
		}
		if flushErr := c.maybeFlush(time.Now()); flushErr != nil {
			writeCollectorFrame(connection, privilegedTrafficSnapshot{LastError: flushErr.Error()})
			return
		}
		snapshot := c.accumulator.snapshot(time.Now())
		if lastErr := c.consumer.LastError(); lastErr != nil {
			snapshot.LastError = lastErr.Error()
		}
		sort.Slice(snapshot.Processes, func(i, j int) bool { return snapshot.Processes[i].PID < snapshot.Processes[j].PID })
		if !writeCollectorFrame(connection, snapshot) {
			return
		}
		if err != nil {
			return
		}
	}
}

func writeCollectorFrame(w io.Writer, value any) bool {
	raw, err := jsonv2.Marshal(value)
	if err != nil {
		return false
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err == nil
}

func (c *kernelNetworkCollector) stop() {
	if c.consumer != nil {
		_ = c.consumer.Stop()
	}
	if c.session != nil {
		_ = c.session.Stop()
	}
}

func readPrivilegedTraffic() (privilegedTrafficSnapshot, error) {
	collectorClientMu.Lock()
	defer collectorClientMu.Unlock()

	if time.Now().Before(collectorMissingUntil) {
		return privilegedTrafficSnapshot{}, errors.New(collectorMissingErrStr)
	}

	reqLine := []byte(`{"version":1,"command":"snapshot"}` + "\n")
	for attempt := 0; attempt < 2; attempt++ {
		if collectorClientConn == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
			conn, err := winio.DialPipeContext(ctx, networkCollectorPipe)
			cancel()
			if err != nil {
				msg := fmt.Sprintf("进程网络后台服务未运行: %v", err)
				collectorMissingUntil = time.Now().Add(collectorMissingBackoff)
				collectorMissingErrStr = msg
				return privilegedTrafficSnapshot{}, errors.New(msg)
			}
			collectorClientConn = conn
			collectorClientReader = bufio.NewReaderSize(conn, 16*1024)
		}

		_ = collectorClientConn.SetDeadline(time.Now().Add(time.Second))
		if _, err := collectorClientConn.Write(reqLine); err != nil {
			resetCollectorClientLocked()
			if attempt == 0 {
				continue
			}
			return privilegedTrafficSnapshot{}, err
		}
		// Refresh LimitReader per response without recreating the connection.
		line, err := readLineLimited(collectorClientReader, collectorMaxResponseBytes)
		if err != nil {
			resetCollectorClientLocked()
			if attempt == 0 {
				continue
			}
			return privilegedTrafficSnapshot{}, err
		}
		var snapshot privilegedTrafficSnapshot
		if err := jsonv2.Unmarshal(line, &snapshot); err != nil {
			resetCollectorClientLocked()
			return privilegedTrafficSnapshot{}, err
		}
		collectorMissingUntil = time.Time{}
		collectorMissingErrStr = ""
		if snapshot.LastError != "" {
			return snapshot, errors.New(snapshot.LastError)
		}
		return snapshot, nil
	}
	return privilegedTrafficSnapshot{}, errors.New("进程网络后台服务通信失败")
}

func readLineLimited(reader *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := reader.ReadLine()
		if len(chunk) > 0 {
			if len(buf)+len(chunk) > maxBytes {
				return nil, errors.New("进程网络响应过大")
			}
			buf = append(buf, chunk...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func resetCollectorClientLocked() {
	if collectorClientConn != nil {
		_ = collectorClientConn.Close()
		collectorClientConn = nil
	}
	collectorClientReader = nil
}
