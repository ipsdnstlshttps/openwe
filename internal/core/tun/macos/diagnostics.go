//go:build darwin

package macos

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

// diagnostics reduces upstream output to fixed categories. Raw messages,
// passwords, domains and addresses are never retained or returned to the UI.
type diagnostics struct {
	mu              sync.Mutex
	reason          string
	started         chan struct{}
	readyOnce       sync.Once
	cleanExit       bool
	wireGuardEvents [3]int
	directEvents    [3 + len(directFailureKinds)]int
	warpRuleEvents  [2]int
	markerProgress  [10 + len(directFailureKinds)]int
}

func (d *diagnostics) Write(data []byte) (int, error) {
	message := strings.ToLower(string(data))
	d.consumeMarkers(message)
	reason := ""
	switch {
	case strings.Contains(message, "egg-worker: xray-egress-route"):
		reason = "до сервера профиля не подтверждён прямой маршрут через физический интерфейс"
	case strings.Contains(message, "egg-worker: xray-start-timeout"):
		reason = "Xray не подтвердил запуск TUN"
	case strings.Contains(message, "egg-worker: xray-interface"):
		reason = "Xray не создал ожидаемый utun с локальным IPv4"
	case strings.Contains(message, "egg-worker: xray-routes-ipv4"):
		reason = "utun Xray найден, но системный маршрут IPv4 через него не подтверждён"
	case strings.Contains(message, "egg-worker: xray-ipv6-address"):
		reason = "macOS не назначила локальный IPv6-адрес интерфейсу Xray"
	case strings.Contains(message, "egg-worker: xray-routes-ipv6"):
		reason = "utun Xray найден, но системный маршрут IPv6 через него не подтверждён"
	case strings.Contains(message, "egg-worker: xray-routes-dns"):
		reason = "utun Xray найден, но маршрут к DNS через него не подтверждён"
	case strings.Contains(message, "egg-worker: dns-setup"):
		reason = "не удалось переключить системный DNS в туннель; подключение остановлено"
	case strings.Contains(message, "egg-worker: dns-restore"):
		reason = "не удалось восстановить прежний DNS; требуется повторный запуск Openwe"
	case strings.Contains(message, "egg-worker: binary-read"):
		reason = "worker не смог прочитать переданное ядро"
	case strings.Contains(message, "egg-worker: config-read"):
		reason = "worker не смог прочитать конфигурацию сессии"
	case strings.Contains(message, "egg-worker: binary-integrity"):
		reason = "проверка целостности ядра в worker не пройдена"
	case strings.Contains(message, "egg-worker: temp-directory"), strings.Contains(message, "egg-worker: session-write"):
		reason = "worker не смог подготовить закрытый каталог сессии"
	case strings.Contains(message, "egg-worker: core-exec"):
		reason = "macOS не разрешила запустить копию сетевого ядра"
	case strings.Contains(message, "operation not permitted"), strings.Contains(message, "permission denied"):
		reason = "macOS отказала в доступе при настройке TUN"
	case strings.Contains(message, "bad tun name"), strings.Contains(message, "create tun"), strings.Contains(message, "configure tun"):
		reason = "ядро не смогло создать или настроить интерфейс TUN"
	case strings.Contains(message, "authentication failed"), strings.Contains(message, "authentication error"), strings.Contains(message, "auth failed"), strings.Contains(message, "status code: 401"):
		reason = "сервер отклонил авторизацию"
	case strings.Contains(message, "x509"), strings.Contains(message, "certificate"), strings.Contains(message, "crypto_error"):
		reason = "не удалось проверить TLS-сертификат или согласовать TLS с сервером"
	case strings.Contains(message, "timeout"), strings.Contains(message, "deadline exceeded"), strings.Contains(message, "no recent network activity"):
		reason = "сервер не ответил вовремя; проверьте доступность QUIC/UDP"
	case strings.Contains(message, "connection refused"):
		reason = "сервер отклонил соединение"
	case strings.Contains(message, "network is unreachable"), strings.Contains(message, "no route to host"):
		reason = "нет сетевого пути до сервера"
	case strings.Contains(message, "tls:"):
		reason = "ошибка TLS при подключении к серверу"
	case strings.Contains(message, "remote error"), strings.Contains(message, "connection reset"):
		reason = "сервер или сеть прервали соединение"
	}
	if reason != "" {
		d.mu.Lock()
		d.reason = reason
		d.mu.Unlock()
	}
	return len(data), nil
}
func (d *diagnostics) Reason() string { d.mu.Lock(); defer d.mu.Unlock(); return d.reason }

// Unix streams may split readiness/control markers at any byte. Retain only
// prefix lengths, never partial upstream lines that could contain credentials.
func (d *diagnostics) consumeMarkers(message string) {
	patterns := [10 + len(directFailureKinds)]string{"egg-worker: network-ready", "egg-worker: session-clean", xrayWireGuardMarkers[0], xrayWireGuardMarkers[1], xrayWireGuardMarkers[2], xrayDirectMarkers[0], xrayDirectMarkers[1], xrayDirectMarkers[2]}
	for i, kind := range directFailureKinds {
		patterns[8+i] = kind.marker
	}
	copy(patterns[8+len(directFailureKinds):], xrayWarpRuleMarkers[:])
	d.mu.Lock()
	defer d.mu.Unlock()
	ready := false
	for i := 0; i < len(message); i++ {
		for n, pattern := range patterns {
			if matchLogMarker(pattern, message[i], &d.markerProgress[n]) {
				switch n {
				case 0:
					ready = true
				case 1:
					d.cleanExit = true
				case 2, 3, 4:
					d.wireGuardEvents[n-2]++
				default:
					if n < 8+len(directFailureKinds) {
						d.directEvents[n-5]++
					} else {
						d.warpRuleEvents[n-8-len(directFailureKinds)]++
					}
				}
			}
		}
	}
	if ready && d.started != nil {
		d.readyOnce.Do(func() { close(d.started) })
	}
}

func (d *diagnostics) CleanExit() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.cleanExit }

func (d *diagnostics) WireGuardSummary() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return fmt.Sprintf("WireGuard: отправлено %d инициаций, получено %d ответов, таймаутов %d",
		d.wireGuardEvents[0], d.wireGuardEvents[1], d.wireGuardEvents[2])
}

var xrayWireGuardMarkers = [3]string{
	"egg-worker: xray-wg-send\n",
	"egg-worker: xray-wg-response\n",
	"egg-worker: xray-wg-timeout\n",
}

var xrayDirectMarkers = [3]string{
	"egg-worker: xray-direct-match\n",
	"egg-worker: xray-direct-open\n",
	"egg-worker: xray-direct-error\n",
}

var xrayWarpRuleMarkers = [...]string{
	"egg-worker: xray-warp-domain\n",
	"egg-worker: xray-warp-ip\n",
}

var directFailureKinds = [...]struct{ phrase, marker, name string }{
	{"bound_if", "egg-worker: xray-tcp-bind\n", "привязка к интерфейсу"},
	{"network is unreachable", "egg-worker: xray-tcp-network\n", "сеть недоступна"},
	{"no route to host", "egg-worker: xray-tcp-route\n", "нет маршрута"},
	{"can't assign requested address", "egg-worker: xray-tcp-address\n", "исходный адрес недоступен"},
	{"connection refused", "egg-worker: xray-tcp-refused\n", "отказ"},
	{"timeout", "egg-worker: xray-tcp-timeout\n", "таймаут"},
	{"operation not permitted", "egg-worker: xray-tcp-permission\n", "операция запрещена"},
	{"invalid argument", "egg-worker: xray-tcp-invalid\n", "недопустимый аргумент"},
}

func (d *diagnostics) DirectSummary() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	summary := fmt.Sprintf("Xray direct: выбрано %d, TCP открыто %d, ошибок открытия TCP %d",
		d.directEvents[0], d.directEvents[1], d.directEvents[2])
	for i, kind := range directFailureKinds {
		if count := d.directEvents[3+i]; count > 0 {
			summary += fmt.Sprintf("; %s %d", kind.name, count)
		}
	}
	return summary + fmt.Sprintf("\n  Xray WARP по routes.txt: домены %d, IP %d", d.warpRuleEvents[0], d.warpRuleEvents[1])
}

const xrayStartedLog = "xray 26.11.9 started\n"

type xrayWorkerLog struct {
	ready           chan struct{}
	readyPrefix     int
	control         io.Writer
	prefix          [8]int
	failurePrefixes [len(directFailureKinds)]int
	failureKinds    [len(directFailureKinds)]bool
	tcpFailure      bool
}

// Write forwards only fixed markers. The subprocess can split any log line,
// so keep matched prefix lengths across writes without saving the raw line.
func (l *xrayWorkerLog) Write(data []byte) (int, error) {
	phrases := [8]string{
		"sending handshake initiation", "received handshake response", "handshake did not complete",
		"taking detour [lan-direct]", "proxy/freedom: connection opened to tcp:", "failed to open connection to tcp:",
		"hit route rule: [egg-warp-domain]", "hit route rule: [egg-warp-ip]",
	}
	markers := [8]string{
		xrayWireGuardMarkers[0], xrayWireGuardMarkers[1], xrayWireGuardMarkers[2],
		xrayDirectMarkers[0], xrayDirectMarkers[1], xrayDirectMarkers[2],
		xrayWarpRuleMarkers[0], xrayWarpRuleMarkers[1],
	}
	message := strings.ToLower(string(data))
	for i := range len(message) {
		if l.ready != nil && matchLogMarker(xrayStartedLog, message[i], &l.readyPrefix) {
			close(l.ready)
			l.ready = nil
		}
		for n, phrase := range phrases {
			if matchLogMarker(phrase, message[i], &l.prefix[n]) {
				io.WriteString(l.control, markers[n])
				if n == 5 {
					l.tcpFailure = true
				}
			}
		}
		for n, kind := range directFailureKinds {
			if matchLogMarker(kind.phrase, message[i], &l.failurePrefixes[n]) {
				l.failureKinds[n] = true
			}
		}
		if message[i] == '\n' {
			if l.tcpFailure {
				for n, kind := range directFailureKinds {
					if l.failureKinds[n] {
						io.WriteString(l.control, kind.marker)
					}
				}
			}
			clear(l.failureKinds[:])
			l.tcpFailure = false
		}
	}
	return len(data), nil
}

func matchLogMarker(pattern string, current byte, position *int) bool {
	if current == pattern[*position] {
		*position++
	} else if current == pattern[0] {
		*position = 1
	} else {
		*position = 0
	}
	if *position == len(pattern) {
		*position = 0
		return true
	}
	return false
}
