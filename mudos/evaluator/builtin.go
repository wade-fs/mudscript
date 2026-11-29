package evaluator

import (
	"sync"

	"mudos/object"
)

var (
	builtinsMu sync.RWMutex
	builtins   = map[string]*object.Builtin{
		// LPC scripts use Efuns provided by the driver.
		// This map can be empty or only contain internal engine built-ins if needed.
	}
)

func RegisterBuiltin(name string, builtin *object.Builtin) {
	builtinsMu.Lock()
	builtins[name] = builtin
	builtinsMu.Unlock()
}

func getBuiltin(name string) (*object.Builtin, bool) {
	builtinsMu.RLock()
	b, ok := builtins[name]
	builtinsMu.RUnlock()
	return b, ok
}
