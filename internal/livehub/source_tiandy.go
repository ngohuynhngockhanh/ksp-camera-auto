package livehub

import (
	"context"
	"sync"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

// Compile-time checks that *tiandySource satisfies StreamSource and TransportReporter.
var (
	_ StreamSource      = (*tiandySource)(nil)
	_ TransportReporter = (*tiandySource)(nil)
)

type tiandySource struct {
	sess      *tiandy.RealPlaySession
	closeOnce sync.Once
}

// NewTiandySource opens a pure-Go Tiandy NVSS binary RealPlay stream over
// TCP 3001 (with automatic fallback to TCP 3000 when opts.Port == 0) wrapped
// as a livehub.StreamSource.
//
// channel0 is 0-based (matching livehub.StreamKey.Channel); stream is 0=Main,
// 1=Sub1, 2=Sub2. opts.DialContext supports proxy.RouterDialer seamlessly.
func NewTiandySource(ctx context.Context, opts tiandy.RealPlayOptions, channel0, stream int) (StreamSource, error) {
	sess, err := tiandy.OpenRealPlay(ctx, opts, channel0, stream)
	if err != nil {
		return nil, err
	}
	return &tiandySource{sess: sess}, nil
}

// Transport identifies the active Tiandy NVSS binary RealPlay transport.
func (s *tiandySource) Transport() string {
	if s == nil {
		return ""
	}
	return "tiandy-3001"
}

func (s *tiandySource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.sess.ReadFrame(ctx)
}

func (s *tiandySource) MakeKeyFrame() error {
	return s.sess.MakeKeyFrame()
}

func (s *tiandySource) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		if s.sess != nil {
			firstErr = s.sess.Close()
		}
	})
	return firstErr
}
