//go:build !skyfuse

package mount

import (
	"errors"

	"github.com/fried0onion/SkyFiles/internal/ops"
)

const fuseUnavailableMessage = "built without FUSE support; rebuild with -tags skyfuse (Linux also fuse3)"

func fuseAvailable() error {
	return errors.New(fuseUnavailableMessage)
}

func startFuse(engine *ops.Engine, scope, sessionID, mountpoint string) (func() error, <-chan struct{}, error) {
	return nil, nil, fuseAvailable()
}
