package windows

import (
	"unsafe"

	win "golang.org/x/sys/windows"
)

var (
	ipHelper           = win.NewLazySystemDLL("iphlpapi.dll")
	getIPForwardTable2 = ipHelper.NewProc("GetIpForwardTable2")
	freeMIBTable       = ipHelper.NewProc("FreeMibTable")
)

// MIB_IPFORWARD_ROW2 and MIB_IPFORWARD_TABLE2 from the Windows SDK. Only the
// interface, destination family and prefix length are needed here.
type ipForwardRow struct {
	luid         uint64
	index        uint32
	family       uint16
	_            [26]byte // Remainder of SOCKADDR_INET.
	prefixLength uint8
	_            [63]byte
}

type ipForwardTable struct {
	count uint32
	first ipForwardRow
}

func competingDefaultRoute() bool {
	var table *ipForwardTable
	status, _, _ := getIPForwardTable2.Call(win.AF_UNSPEC, uintptr(unsafe.Pointer(&table)))
	if status != 0 || table == nil {
		return false
	}
	defer freeMIBTable.Call(uintptr(unsafe.Pointer(table)))
	if table.count > 1<<20 {
		return false
	}
	for _, route := range unsafe.Slice(&table.first, table.count) {
		if route.prefixLength > 1 && (route.family != win.AF_INET6 || route.prefixLength != 3) {
			continue
		}
		if competing, _ := foreignInterface(route.index); competing {
			return true
		}
	}
	return false
}
