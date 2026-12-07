package livehub

import (
	"context"
	"sync"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

// Compile-time checks that *hik8000Source satisfies StreamSource and TransportReporter.
var (
	_ StreamSource      = (*hik8000Source)(nil)
	_ TransportReporter = (*hik8000Source)(nil)
)

type hik8000Source struct {
	client    *hik8000.Client
	sess      *hik8000.RealPlaySession
	closeOnce sync.Once
}

// NewHik8000Source dials a Hikvision/EZVIZ camera on Port 8000 / TLS 8443 via
// pure-Go hik8000.Dial and opens a live TCP/TLS RealPlay stream wrapped as a
// livehub.StreamSource.
//
// channel is 0-based (matching livehub.StreamKey.Channel and NewDahuaSource)
// and converted to Hikvision's 1-based channel numbering internally.
// stream is 0-based (0=Main HD, 1=Sub1 SD, 2=Sub2).
// opts.Password is forwarded as the optional stream decryption key candidate.
func NewHik8000Source(ctx context.Context, opts hik8000.Options, channel, stream int) (StreamSource, error) {
	cli, err := hik8000.Dial(ctx, opts)
	if err != nil {
		return nil, err
	}
	hikCh := channel + 1
	if hikCh < 1 {
		hikCh = 1
	}
	rpOpts := hik8000.RealPlayOptions{
		StreamSecret: opts.Password,
	}
	sess, err := cli.OpenRealPlay(ctx, hikCh, stream, rpOpts)
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	return &hik8000Source{
		client: cli,
		sess:   sess,
	}, nil
}

// Transport identifies the active Hikvision Port 8000/8443 RealPlay transport.
func (s *hik8000Source) Transport() string {
	if s == nil {
		return ""
	}
	return "hik8000"
}

func (s *hik8000Source) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	return s.sess.ReadFrame(ctx)
}

func (s *hik8000Source) MakeKeyFrame() error {
	return s.sess.MakeKeyFrame()
}

func (s *hik8000Source) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		if s.sess != nil {
			if err := s.sess.Close(); err != nil {
				firstErr = err
			}
		}
		if s.client != nil {
			if err := s.client.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}
