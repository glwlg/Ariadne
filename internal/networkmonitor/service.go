package networkmonitor

import (
	"sort"
	"sync"
	"time"
)

const snapshotCoalesceTTL = 400 * time.Millisecond

type AdapterTraffic struct {
	Name                   string  `json:"name"`
	Alias                  string  `json:"alias"`
	Description            string  `json:"description"`
	InterfaceIndex         uint32  `json:"interfaceIndex"`
	Operational            bool    `json:"operational"`
	TransmitLinkBitsPerSec uint64  `json:"transmitLinkBitsPerSec"`
	ReceiveLinkBitsPerSec  uint64  `json:"receiveLinkBitsPerSec"`
	BytesSent              uint64  `json:"bytesSent"`
	BytesReceived          uint64  `json:"bytesReceived"`
	UploadBytesPerSecond   float64 `json:"uploadBytesPerSecond"`
	DownloadBytesPerSecond float64 `json:"downloadBytesPerSecond"`
}

type TrafficSnapshot struct {
	TimestampUnix          int64            `json:"timestampUnix"`
	AdapterCount           int              `json:"adapterCount"`
	ActiveAdapterCount     int              `json:"activeAdapterCount"`
	BytesSent              uint64           `json:"bytesSent"`
	BytesReceived          uint64           `json:"bytesReceived"`
	UploadBytesPerSecond   float64          `json:"uploadBytesPerSecond"`
	DownloadBytesPerSecond float64          `json:"downloadBytesPerSecond"`
	Adapters               []AdapterTraffic `json:"adapters"`
	LastError              string           `json:"lastError,omitempty"`
}

type ProcessConnection struct {
	LocalAddress           string  `json:"localAddress"`
	RemoteAddress          string  `json:"remoteAddress"`
	UploadBytesPerSecond   float64 `json:"uploadBytesPerSecond"`
	DownloadBytesPerSecond float64 `json:"downloadBytesPerSecond"`
	BytesSent              uint64  `json:"bytesSent"`
	BytesReceived          uint64  `json:"bytesReceived"`
}

type ProcessTraffic struct {
	PID                    uint32              `json:"pid"`
	Name                   string              `json:"name"`
	Path                   string              `json:"path,omitempty"`
	IconURL                string              `json:"iconUrl,omitempty"`
	UploadBytesPerSecond   float64             `json:"uploadBytesPerSecond"`
	DownloadBytesPerSecond float64             `json:"downloadBytesPerSecond"`
	BytesSent              uint64              `json:"bytesSent"`
	BytesReceived          uint64              `json:"bytesReceived"`
	Connections            []ProcessConnection `json:"connections"`
}

type ProcessTrafficSnapshot struct {
	TimestampUnix          int64            `json:"timestampUnix"`
	ProcessCount           int              `json:"processCount"`
	ConnectionCount        int              `json:"connectionCount"`
	UploadBytesPerSecond   float64          `json:"uploadBytesPerSecond"`
	DownloadBytesPerSecond float64          `json:"downloadBytesPerSecond"`
	Processes              []ProcessTraffic `json:"processes"`
	LastError              string           `json:"lastError,omitempty"`
}

type interfaceCounter struct {
	name                   string
	alias                  string
	description            string
	interfaceIndex         uint32
	operational            bool
	transmitLinkBitsPerSec uint64
	receiveLinkBitsPerSec  uint64
	bytesSent              uint64
	bytesReceived          uint64
}

type counterReader func() ([]interfaceCounter, error)

type counterPoint struct {
	bytesSent     uint64
	bytesReceived uint64
}

type processCounter struct {
	pid                    uint32
	name                   string
	path                   string
	uploadBytesPerSecond   float64
	downloadBytesPerSecond float64
	bytesSent              uint64
	bytesReceived          uint64
	connections            []ProcessConnection
}

type processCounterReader func() ([]processCounter, error)

type trafficFlight struct {
	done     chan struct{}
	snapshot TrafficSnapshot
}

type processFlight struct {
	done     chan struct{}
	snapshot ProcessTrafficSnapshot
}

type Service struct {
	reader        counterReader
	processReader processCounterReader
	now           func() time.Time

	trafficMu       sync.Mutex
	previous        map[uint32]counterPoint
	seenAt          time.Time
	cachedTraffic   TrafficSnapshot
	cachedTrafficAt time.Time
	trafficInflight *trafficFlight

	processMu       sync.Mutex
	processAdapters map[uint32]counterPoint
	processAdpAt    time.Time
	processPrevious map[uint32]counterPoint
	processSeenAt   time.Time
	cachedProcess   ProcessTrafficSnapshot
	cachedProcessAt time.Time
	processInflight *processFlight

	iconMu      sync.RWMutex
	processIcon func(string) string
}

func NewService() *Service {
	return NewServiceWithReader(readInterfaceCounters)
}

func NewServiceWithReader(reader counterReader) *Service {
	if reader == nil {
		reader = func() ([]interfaceCounter, error) { return nil, nil }
	}
	return &Service{
		reader:          reader,
		now:             time.Now,
		previous:        map[uint32]counterPoint{},
		processReader:   readProcessCounters,
		processAdapters: map[uint32]counterPoint{},
		processPrevious: map[uint32]counterPoint{},
	}
}

func (s *Service) SetProcessIconResolver(resolve func(string) string) {
	s.iconMu.Lock()
	s.processIcon = resolve
	s.iconMu.Unlock()
}

func (s *Service) getProcessIconResolver() func(string) string {
	s.iconMu.RLock()
	fn := s.processIcon
	s.iconMu.RUnlock()
	return fn
}

func (s *Service) Snapshot() TrafficSnapshot {
	now := s.now()
	s.trafficMu.Lock()
	if !s.cachedTrafficAt.IsZero() && now.Sub(s.cachedTrafficAt) < snapshotCoalesceTTL {
		cached := s.cachedTraffic
		s.trafficMu.Unlock()
		return cached
	}
	if flight := s.trafficInflight; flight != nil {
		s.trafficMu.Unlock()
		<-flight.done
		return flight.snapshot
	}
	flight := &trafficFlight{done: make(chan struct{})}
	s.trafficInflight = flight
	s.trafficMu.Unlock()

	counters, err := s.reader()
	sort.SliceStable(counters, func(i, j int) bool {
		if counters[i].operational != counters[j].operational {
			return counters[i].operational
		}
		return counters[i].name < counters[j].name
	})

	s.trafficMu.Lock()
	elapsedSeconds := 0.0
	if !s.seenAt.IsZero() {
		elapsedSeconds = now.Sub(s.seenAt).Seconds()
	}

	nextPrevious := make(map[uint32]counterPoint, len(counters))
	snapshot := TrafficSnapshot{
		TimestampUnix: now.Unix(),
		AdapterCount:  len(counters),
		Adapters:      make([]AdapterTraffic, 0, len(counters)),
	}
	if err != nil {
		snapshot.LastError = err.Error()
	}

	for _, counter := range counters {
		uploadRate := 0.0
		downloadRate := 0.0
		if previous, ok := s.previous[counter.interfaceIndex]; ok && elapsedSeconds > 0 {
			uploadRate = bytesPerSecond(counter.bytesSent, previous.bytesSent, elapsedSeconds)
			downloadRate = bytesPerSecond(counter.bytesReceived, previous.bytesReceived, elapsedSeconds)
		}

		if counter.operational {
			snapshot.ActiveAdapterCount++
		}
		snapshot.BytesSent += counter.bytesSent
		snapshot.BytesReceived += counter.bytesReceived
		snapshot.UploadBytesPerSecond += uploadRate
		snapshot.DownloadBytesPerSecond += downloadRate
		snapshot.Adapters = append(snapshot.Adapters, AdapterTraffic{
			Name:                   counter.name,
			Alias:                  counter.alias,
			Description:            counter.description,
			InterfaceIndex:         counter.interfaceIndex,
			Operational:            counter.operational,
			TransmitLinkBitsPerSec: counter.transmitLinkBitsPerSec,
			ReceiveLinkBitsPerSec:  counter.receiveLinkBitsPerSec,
			BytesSent:              counter.bytesSent,
			BytesReceived:          counter.bytesReceived,
			UploadBytesPerSecond:   uploadRate,
			DownloadBytesPerSecond: downloadRate,
		})
		nextPrevious[counter.interfaceIndex] = counterPoint{
			bytesSent:     counter.bytesSent,
			bytesReceived: counter.bytesReceived,
		}
	}

	s.previous = nextPrevious
	s.seenAt = now
	s.cachedTraffic = snapshot
	s.cachedTrafficAt = now
	s.trafficInflight = nil
	flight.snapshot = snapshot
	close(flight.done)
	s.trafficMu.Unlock()
	return snapshot
}

func (s *Service) ProcessSnapshot() ProcessTrafficSnapshot {
	now := s.now()
	s.processMu.Lock()
	if !s.cachedProcessAt.IsZero() && now.Sub(s.cachedProcessAt) < snapshotCoalesceTTL {
		cached := s.cachedProcess
		s.processMu.Unlock()
		return cached
	}
	if flight := s.processInflight; flight != nil {
		s.processMu.Unlock()
		<-flight.done
		return flight.snapshot
	}
	flight := &processFlight{done: make(chan struct{})}
	s.processInflight = flight
	s.processMu.Unlock()

	// Perform IPC / Win32 syscalls and adapter reads in parallel completely outside locks.
	var (
		counters        []processCounter
		err             error
		adapterCounters []interfaceCounter
		adapterErr      error
		wg              sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		counters, err = s.processReader()
	}()
	go func() {
		defer wg.Done()
		adapterCounters, adapterErr = s.reader()
	}()
	wg.Wait()

	// Resolve process icons outside any mutex.
	iconResolver := s.getProcessIconResolver()
	icons := make([]string, len(counters))
	if iconResolver != nil {
		for i := range counters {
			if counters[i].path != "" {
				icons[i] = iconResolver(counters[i].path)
			}
		}
	}

	s.processMu.Lock()
	elapsedSeconds := 0.0
	if !s.processSeenAt.IsZero() {
		elapsedSeconds = now.Sub(s.processSeenAt).Seconds()
	}
	nextPrevious := make(map[uint32]counterPoint, len(counters))
	for index := range counters {
		counter := &counters[index]
		if previous, ok := s.processPrevious[counter.pid]; ok && elapsedSeconds > 0 {
			counter.uploadBytesPerSecond = bytesPerSecond(counter.bytesSent, previous.bytesSent, elapsedSeconds)
			counter.downloadBytesPerSecond = bytesPerSecond(counter.bytesReceived, previous.bytesReceived, elapsedSeconds)
		}
		nextPrevious[counter.pid] = counterPoint{bytesSent: counter.bytesSent, bytesReceived: counter.bytesReceived}
	}
	s.processPrevious = nextPrevious
	s.processSeenAt = now

	snapshot := ProcessTrafficSnapshot{TimestampUnix: now.Unix()}
	if err != nil {
		snapshot.LastError = err.Error()
	}
	for index, counter := range counters {
		process := ProcessTraffic{
			PID:                    counter.pid,
			Name:                   counter.name,
			Path:                   counter.path,
			IconURL:                icons[index],
			UploadBytesPerSecond:   counter.uploadBytesPerSecond,
			DownloadBytesPerSecond: counter.downloadBytesPerSecond,
			BytesSent:              counter.bytesSent,
			BytesReceived:          counter.bytesReceived,
			Connections:            counter.connections,
		}
		sort.SliceStable(process.Connections, func(i, j int) bool {
			left := process.Connections[i].DownloadBytesPerSecond + process.Connections[i].UploadBytesPerSecond
			right := process.Connections[j].DownloadBytesPerSecond + process.Connections[j].UploadBytesPerSecond
			return left > right
		})
		snapshot.UploadBytesPerSecond += process.UploadBytesPerSecond
		snapshot.DownloadBytesPerSecond += process.DownloadBytesPerSecond
		snapshot.ConnectionCount += len(process.Connections)
		snapshot.Processes = append(snapshot.Processes, process)
	}

	adapterUpload, adapterDownload := s.computeProcessAdapterRatesLocked(now, adapterCounters)
	if adapterErr == nil {
		attributedUpload := snapshot.UploadBytesPerSecond
		attributedDownload := snapshot.DownloadBytesPerSecond
		snapshot.UploadBytesPerSecond = adapterUpload
		snapshot.DownloadBytesPerSecond = adapterDownload
		residualUpload := max(0, adapterUpload-attributedUpload)
		residualDownload := max(0, adapterDownload-attributedDownload)
		if residualUpload > 0 || residualDownload > 0 {
			merged := false
			for index := range snapshot.Processes {
				if snapshot.Processes[index].PID == 0 {
					snapshot.Processes[index].UploadBytesPerSecond += residualUpload
					snapshot.Processes[index].DownloadBytesPerSecond += residualDownload
					merged = true
					break
				}
			}
			if !merged {
				snapshot.Processes = append(snapshot.Processes, ProcessTraffic{
					Name:                   "系统/其他",
					UploadBytesPerSecond:   residualUpload,
					DownloadBytesPerSecond: residualDownload,
					Connections:            []ProcessConnection{},
				})
			}
		}
	} else if snapshot.LastError == "" {
		snapshot.LastError = adapterErr.Error()
	}

	sort.SliceStable(snapshot.Processes, func(i, j int) bool {
		left := snapshot.Processes[i].DownloadBytesPerSecond + snapshot.Processes[i].UploadBytesPerSecond
		right := snapshot.Processes[j].DownloadBytesPerSecond + snapshot.Processes[j].UploadBytesPerSecond
		if left != right {
			return left > right
		}
		return snapshot.Processes[i].Name < snapshot.Processes[j].Name
	})
	snapshot.ProcessCount = len(snapshot.Processes)

	s.cachedProcess = snapshot
	s.cachedProcessAt = now
	s.processInflight = nil
	flight.snapshot = snapshot
	close(flight.done)
	s.processMu.Unlock()
	return snapshot
}

func (s *Service) computeProcessAdapterRatesLocked(now time.Time, counters []interfaceCounter) (float64, float64) {
	elapsedSeconds := 0.0
	if !s.processAdpAt.IsZero() {
		elapsedSeconds = now.Sub(s.processAdpAt).Seconds()
	}
	next := make(map[uint32]counterPoint, len(counters))
	upload := 0.0
	download := 0.0
	for _, counter := range counters {
		if previous, ok := s.processAdapters[counter.interfaceIndex]; ok && elapsedSeconds > 0 {
			upload += bytesPerSecond(counter.bytesSent, previous.bytesSent, elapsedSeconds)
			download += bytesPerSecond(counter.bytesReceived, previous.bytesReceived, elapsedSeconds)
		}
		next[counter.interfaceIndex] = counterPoint{bytesSent: counter.bytesSent, bytesReceived: counter.bytesReceived}
	}
	s.processAdapters = next
	s.processAdpAt = now
	return upload, download
}

func bytesPerSecond(current uint64, previous uint64, elapsedSeconds float64) float64 {
	if current < previous || elapsedSeconds <= 0 {
		return 0
	}
	return float64(current-previous) / elapsedSeconds
}
