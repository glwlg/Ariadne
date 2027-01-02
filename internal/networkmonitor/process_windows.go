//go:build windows

package networkmonitor

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	afINET              = 2
	afINET6             = 23
	tcpTableOwnerPIDAll = 5
	tcpStateEstablished = 5
	udpTableOwnerPID    = 1
	errorInsufficient   = 122
)

var (
	iphlpapi                    = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTCPTable     = iphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUDPTable     = iphlpapi.NewProc("GetExtendedUdpTable")
	defaultProcessIdentityCache = newProcessIdentityCache()
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	PID        uint32
}

type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	PID           uint32
}

type mibUDPRowOwnerPID struct {
	LocalAddr uint32
	LocalPort uint32
	PID       uint32
}

type mibUDP6RowOwnerPID struct {
	LocalAddr    [16]byte
	LocalScopeID uint32
	LocalPort    uint32
	PID          uint32
}

type pidConnection struct {
	pid  uint32
	conn ProcessConnection
}

func readProcessCounters() ([]processCounter, error) {
	var (
		traffic    privilegedTrafficSnapshot
		trafficErr error
		conns      []pidConnection
		connsErr   error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		traffic, trafficErr = readPrivilegedTraffic()
	}()
	go func() {
		defer wg.Done()
		conns, connsErr = activeSocketConnections()
	}()
	wg.Wait()

	byPID := make(map[uint32]*processCounter, len(traffic.Processes))
	activeKeys := make(map[processCacheKey]struct{}, len(traffic.Processes)+len(conns))
	ensure := func(pid uint32) *processCounter {
		if counter := byPID[pid]; counter != nil {
			return counter
		}
		key, namePath := resolveWindowsProcessIdentity(pid, activeKeys)
		counter := &processCounter{
			pid:         pid,
			createTime:  key.createTime,
			name:        namePath[0],
			path:        namePath[1],
			connections: []ProcessConnection{},
		}
		byPID[pid] = counter
		return counter
	}

	for _, process := range traffic.Processes {
		counter := ensure(process.PID)
		counter.bytesSent = process.BytesSent
		counter.bytesReceived = process.BytesReceived
	}
	for _, entry := range conns {
		counter := ensure(entry.pid)
		counter.connections = append(counter.connections, entry.conn)
	}
	defaultProcessIdentityCache.evictExcept(activeKeys)

	counters := make([]processCounter, 0, len(byPID))
	for _, counter := range byPID {
		counters = append(counters, *counter)
	}
	sort.Slice(counters, func(i, j int) bool {
		if counters[i].pid != counters[j].pid {
			return counters[i].pid < counters[j].pid
		}
		return counters[i].name < counters[j].name
	})
	if trafficErr != nil {
		return counters, trafficErr
	}
	return counters, connsErr
}

func activeSocketConnections() ([]pidConnection, error) {
	var (
		tcp4    []mibTCPRowOwnerPID
		tcp4Err error
		tcp6    []mibTCP6RowOwnerPID
		tcp6Err error
		udp4    []mibUDPRowOwnerPID
		udp4Err error
		udp6    []mibUDP6RowOwnerPID
		udp6Err error
		wg      sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); tcp4, tcp4Err = establishedTCPRows() }()
	go func() { defer wg.Done(); tcp6, tcp6Err = establishedTCP6Rows() }()
	go func() { defer wg.Done(); udp4, udp4Err = udp4Rows() }()
	go func() { defer wg.Done(); udp6, udp6Err = udp6Rows() }()
	wg.Wait()

	out := make([]pidConnection, 0, len(tcp4)+len(tcp6)+len(udp4)+len(udp6))
	for _, row := range tcp4 {
		out = append(out, pidConnection{
			pid: row.PID,
			conn: ProcessConnection{
				Protocol:      "TCP",
				LocalAddress:  ipv4HostPort(row.LocalAddr, networkPort(row.LocalPort)),
				RemoteAddress: ipv4HostPort(row.RemoteAddr, networkPort(row.RemotePort)),
			},
		})
	}
	for _, row := range tcp6 {
		out = append(out, pidConnection{
			pid: row.PID,
			conn: ProcessConnection{
				Protocol:      "TCP6",
				LocalAddress:  ipv6HostPort(row.LocalAddr, networkPort(row.LocalPort)),
				RemoteAddress: ipv6HostPort(row.RemoteAddr, networkPort(row.RemotePort)),
			},
		})
	}
	for _, row := range udp4 {
		out = append(out, pidConnection{
			pid: row.PID,
			conn: ProcessConnection{
				Protocol:      "UDP",
				LocalAddress:  ipv4HostPort(row.LocalAddr, networkPort(row.LocalPort)),
				RemoteAddress: "*",
			},
		})
	}
	for _, row := range udp6 {
		out = append(out, pidConnection{
			pid: row.PID,
			conn: ProcessConnection{
				Protocol:      "UDP6",
				LocalAddress:  ipv6HostPort(row.LocalAddr, networkPort(row.LocalPort)),
				RemoteAddress: "*",
			},
		})
	}

	// Only report error if ALL socket table queries failed (e.g. IPv6 disabled on host should not break IPv4).
	if len(out) == 0 && tcp4Err != nil && tcp6Err != nil && udp4Err != nil && udp6Err != nil {
		return nil, tcp4Err
	}
	return out, nil
}

func fetchExtendedTable(proc *windows.LazyProc, family, tableClass uintptr) ([]byte, error) {
	var size uint32
	for attempt := 0; attempt < 3; attempt++ {
		if size == 0 {
			result, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, family, tableClass, 0)
			if result != errorInsufficient && result != 0 {
				return nil, syscall.Errno(result)
			}
		}
		if size < 4 {
			return nil, nil
		}
		buffer := make([]byte, size)
		result, _, _ := proc.Call(
			uintptr(unsafe.Pointer(&buffer[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
			family,
			tableClass,
			0,
		)
		if result == errorInsufficient {
			continue
		}
		if result != 0 {
			return nil, syscall.Errno(result)
		}
		return buffer, nil
	}
	return nil, syscall.Errno(errorInsufficient)
}

func establishedTCPRows() ([]mibTCPRowOwnerPID, error) {
	buffer, err := fetchExtendedTable(procGetExtendedTCPTable, afINET, tcpTableOwnerPIDAll)
	if err != nil || len(buffer) < 4 {
		return []mibTCPRowOwnerPID{}, err
	}
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	available := (len(buffer) - 4) / rowSize
	if int(count) > available {
		return nil, errors.New("Windows 返回了无效的 IPv4 TCP 连接表")
	}
	rows := make([]mibTCPRowOwnerPID, 0, count)
	for index := 0; index < int(count); index++ {
		row := *(*mibTCPRowOwnerPID)(unsafe.Pointer(&buffer[4+index*rowSize]))
		if row.State == tcpStateEstablished && row.PID != 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func establishedTCP6Rows() ([]mibTCP6RowOwnerPID, error) {
	buffer, err := fetchExtendedTable(procGetExtendedTCPTable, afINET6, tcpTableOwnerPIDAll)
	if err != nil || len(buffer) < 4 {
		return []mibTCP6RowOwnerPID{}, err
	}
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	available := (len(buffer) - 4) / rowSize
	if int(count) > available {
		return nil, errors.New("Windows 返回了无效的 IPv6 TCP 连接表")
	}
	rows := make([]mibTCP6RowOwnerPID, 0, count)
	for index := 0; index < int(count); index++ {
		row := *(*mibTCP6RowOwnerPID)(unsafe.Pointer(&buffer[4+index*rowSize]))
		if row.State == tcpStateEstablished && row.PID != 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func udp4Rows() ([]mibUDPRowOwnerPID, error) {
	buffer, err := fetchExtendedTable(procGetExtendedUDPTable, afINET, udpTableOwnerPID)
	if err != nil || len(buffer) < 4 {
		return []mibUDPRowOwnerPID{}, err
	}
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	rowSize := int(unsafe.Sizeof(mibUDPRowOwnerPID{}))
	available := (len(buffer) - 4) / rowSize
	if int(count) > available {
		return nil, errors.New("Windows 返回了无效的 IPv4 UDP 连接表")
	}
	rows := make([]mibUDPRowOwnerPID, 0, count)
	for index := 0; index < int(count); index++ {
		row := *(*mibUDPRowOwnerPID)(unsafe.Pointer(&buffer[4+index*rowSize]))
		if row.PID != 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func udp6Rows() ([]mibUDP6RowOwnerPID, error) {
	buffer, err := fetchExtendedTable(procGetExtendedUDPTable, afINET6, udpTableOwnerPID)
	if err != nil || len(buffer) < 4 {
		return []mibUDP6RowOwnerPID{}, err
	}
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	rowSize := int(unsafe.Sizeof(mibUDP6RowOwnerPID{}))
	available := (len(buffer) - 4) / rowSize
	if int(count) > available {
		return nil, errors.New("Windows 返回了无效的 IPv6 UDP 连接表")
	}
	rows := make([]mibUDP6RowOwnerPID, 0, count)
	for index := 0; index < int(count); index++ {
		row := *(*mibUDP6RowOwnerPID)(unsafe.Pointer(&buffer[4+index*rowSize]))
		if row.PID != 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func resolveWindowsProcessIdentity(pid uint32, active map[processCacheKey]struct{}) (processCacheKey, [2]string) {
	if pid == 0 {
		key := processCacheKey{pid: 0, createTime: 0}
		return key, defaultProcessIdentityCache.resolve(key, active, func(uint32) [2]string {
			return [2]string{"系统/其他", ""}
		})
	}
	if pid == 4 {
		key := processCacheKey{pid: 4, createTime: 0}
		return key, defaultProcessIdentityCache.resolve(key, active, func(uint32) [2]string {
			return [2]string{"System", ""}
		})
	}

	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		key := processCacheKey{pid: pid, createTime: 0}
		return key, defaultProcessIdentityCache.resolve(key, active, func(p uint32) [2]string {
			return [2]string{fmt.Sprintf("PID %d", p), ""}
		})
	}
	defer windows.CloseHandle(handle)

	var creation, exit, kernel, user windows.Filetime
	var createTime uint64
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err == nil {
		createTime = (uint64(creation.HighDateTime) << 32) | uint64(creation.LowDateTime)
	}
	key := processCacheKey{pid: pid, createTime: createTime}
	namePath := defaultProcessIdentityCache.resolve(key, active, func(p uint32) [2]string {
		return queryProcessHandleNamePath(handle, p)
	})
	return key, namePath
}

func queryProcessHandleNamePath(handle windows.Handle, pid uint32) [2]string {
	buffer := make([]uint16, windows.MAX_PATH*4)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return [2]string{fmt.Sprintf("PID %d", pid), ""}
	}
	path := windows.UTF16ToString(buffer[:size])
	name := strings.TrimSpace(filepath.Base(path))
	if name == "" {
		name = fmt.Sprintf("PID %d", pid)
	}
	return [2]string{name, path}
}

func ipv4String(value uint32) string {
	return netip.AddrFrom4([4]byte{byte(value), byte(value >> 8), byte(value >> 16), byte(value >> 24)}).String()
}

func ipv4HostPort(value uint32, port uint16) string {
	return ipv4String(value) + ":" + strconv.Itoa(int(port))
}

func ipv6HostPort(addr [16]byte, port uint16) string {
	return netip.AddrPortFrom(netip.AddrFrom16(addr), port).String()
}

func networkPort(value uint32) uint16 {
	port := uint16(value)
	return port>>8 | port<<8
}
