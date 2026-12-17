//go:build windows

package netcost

import (
	"runtime"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
)

const rpcEChangedMode = 0x80010106

// readRawCostOS consulta INetworkCostManager::GetCost(DWORD *pCost, NLM_SOCKADDR *pDestIPAddr)
// usando CLSID_NetworkListManager. Retorna (0, false) em qualquer falha (fail-open).
func readRawCostOS() (uint32, bool) {
	type result struct {
		cost uint32
		ok   bool
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
		if hr == nil {
			defer ole.CoUninitialize()
		} else if oleErr, isOle := hr.(*ole.OleError); isOle {
			code := oleErr.Code()
			switch code {
			case 0, 1: // S_OK, S_FALSE
				defer ole.CoUninitialize()
			case rpcEChangedMode:
				// Thread já inicializada em outro apartment: prossegue sem CoUninitialize.
			default:
				ch <- result{}
				return
			}
		} else {
			ch <- result{}
			return
		}

		clsid, err := ole.CLSIDFromString("{DCB00C01-570F-4A9B-8D69-199FDBA5723B}")
		if err != nil {
			ch <- result{}
			return
		}
		iidCostMgr, err := ole.IIDFromString("{DCB00008-570F-4A9B-8D69-199FDBA5723B}")
		if err != nil {
			ch <- result{}
			return
		}

		unk, err := ole.CreateInstance(clsid, ole.IID_IUnknown)
		if err != nil || unk == nil {
			ch <- result{}
			return
		}
		defer unk.Release()

		var costMgrUnk *ole.IUnknown
		vtableUnk := *(*[3]uintptr)(unsafe.Pointer(unk.RawVTable))
		r1, _, _ := syscall.SyscallN(
			vtableUnk[0],
			uintptr(unsafe.Pointer(unk)),
			uintptr(unsafe.Pointer(iidCostMgr)),
			uintptr(unsafe.Pointer(&costMgrUnk)),
		)
		if r1 != 0 || costMgrUnk == nil {
			ch <- result{}
			return
		}
		defer costMgrUnk.Release()

		// INetworkCostManager herda de IUnknown (slots 0..2).
		// Slot 3: GetCost(DWORD *pCost, NLM_SOCKADDR *pDestIPAddr)
		vtableCostMgr := *(*[4]uintptr)(unsafe.Pointer(costMgrUnk.RawVTable))
		var cost uint32
		r2, _, _ := syscall.SyscallN(
			vtableCostMgr[3],
			uintptr(unsafe.Pointer(costMgrUnk)),
			uintptr(unsafe.Pointer(&cost)),
			0, // pDestIPAddr = NULL (custo global da conexão Internet)
		)
		if r2 != 0 {
			ch <- result{}
			return
		}
		ch <- result{cost: cost, ok: true}
	}()

	res := <-ch
	return res.cost, res.ok
}
