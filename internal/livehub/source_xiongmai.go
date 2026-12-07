package livehub

import (
	"context"
	"sync"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Compile-time checks that *xiongmaiSource satisfies StreamSource and TransportReporter.
var (
	_ StreamSource      = (*xiongmaiSource)(nil)
	_ TransportReporter = (*xiongmaiSource)(nil)
)

type xiongmaiSource struct {
	sess      *xiongmai.RealPlaySession
	closeOnce sync.Once
}

// NewXiongmaiSource dials a Xiongmai/XMEye/iCSee camera or NVR over native
// pure-Go Sofia TCP :34567 (OPMonitor Claim + Start) and wraps the live media
// session as a livehub.StreamSource.
//
// channel0 is 0-based (matching livehub.StreamKey.Channel and Xiongmai's native
// 0-based channel numbering). stream is 0-based (0=Main, >=1=Extra1).
func NewXiongmaiSource(ctx context.Context, opts xiongmai.RealPlayOptions, channel0, stream int) (StreamSource, error) {
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}
	sess, err := xiongmai.OpenRealPlay(ctx, opts, channel0, stream)
	if err != nil {
		return nil, err
	}
	return &xiongmaiSource{
		sess: sess,
	}, nil
}

// Transport identifies the active Xiongmai Sofia TCP :34567 RealPlay transport.
func (s *xiongmaiSource) Transport() string {
	if s == nil {
		return ""
	}
	return "xm-34567"
}

func (s *xiongmaiSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.sess.ReadFrame(ctx)
}

func (s *xiongmaiSource) MakeKeyFrame() error {
	return s.sess.MakeKeyFrame()
}

func (s *xiongmaiSource) Close() error {
	var err error
	s.closeOnce.Do(func() {
		if s.sess != nil {
			err = s.sess.Close()
		}
	})
	return err
}
