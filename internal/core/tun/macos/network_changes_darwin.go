//go:build darwin && cgo

package macos

/*
#cgo LDFLAGS: -framework CoreFoundation -framework SystemConfiguration
#include <CoreFoundation/CoreFoundation.h>
#include <SystemConfiguration/SystemConfiguration.h>

static void networkChanged(SCDynamicStoreRef store, CFArrayRef keys, void *info) {}

static CFRunLoopSourceRef watchNetwork(void) {
	SCDynamicStoreRef store = SCDynamicStoreCreate(
		NULL, CFSTR("egg network monitor"), networkChanged, NULL);
	if (store == NULL) {
		return NULL;
	}

	const void *patterns[] = {
		CFSTR("State:/Network/(Global|Service/[^/]+)/(DNS|IPv4|IPv6|Interface)"),
		CFSTR("State:/Network/Interface/[^/]+/(Link|IPv4|IPv6)")
	};
	CFArrayRef keys = CFArrayCreate(NULL, patterns, 2, &kCFTypeArrayCallBacks);
	CFRunLoopSourceRef source = NULL;
	if (keys != NULL) {
		if (SCDynamicStoreSetNotificationKeys(store, NULL, keys)) {
			source = SCDynamicStoreCreateRunLoopSource(NULL, store, 0);
		}
		CFRelease(keys);
	}
	CFRelease(store);
	if (source != NULL) {
		CFRunLoopAddSource(CFRunLoopGetCurrent(), source, kCFRunLoopDefaultMode);
	}
	return source;
}

static void unwatchNetwork(CFRunLoopSourceRef source) {
	CFRunLoopRemoveSource(CFRunLoopGetCurrent(), source, kCFRunLoopDefaultMode);
	CFRelease(source);
}

static Boolean waitNetworkChange(void) {
	return CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.5, true)
		== kCFRunLoopRunHandledSource;
}
*/
import "C"

import (
	"context"
	"runtime"
)

func networkChanges(ctx context.Context) <-chan struct{} {
	events := make(chan struct{}, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		source := C.watchNetwork()
		if source == 0 {
			return
		}
		defer C.unwatchNetwork(source)
		// Check once after subscribing to cover changes during watcher startup.
		events <- struct{}{}
		for ctx.Err() == nil {
			if C.waitNetworkChange() == 0 {
				continue
			}
			select {
			case events <- struct{}{}:
			default:
			}
		}
	}()
	return events
}
