package hik

import (
	"context"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// PrivacyMaskZone re-exports isapi.PrivacyMaskZone (top-left origin).
type PrivacyMaskZone = isapi.PrivacyMaskZone

// PrivacyMask re-exports isapi.PrivacyMask.
type PrivacyMask = isapi.PrivacyMask

// ErrLowPrivilege re-exports isapi.ErrLowPrivilege.
var ErrLowPrivilege = isapi.ErrLowPrivilege

// ErrPrivacyMaskUnsupported re-exports isapi.ErrPrivacyMaskUnsupported.
var ErrPrivacyMaskUnsupported = isapi.ErrPrivacyMaskUnsupported

// GetPrivacyMask reads a 1-based channel's privacy mask configuration via ISAPI.
func (c *Client) GetPrivacyMask(ctx context.Context, ch int) (PrivacyMask, error) {
	return c.isapi.GetPrivacyMask(ctx, ch)
}

// SetPrivacyMask updates a 1-based channel's privacy mask configuration via ISAPI
// (GET-modify-DELETE regions-PUT-GET read-back).
func (c *Client) SetPrivacyMask(ctx context.Context, ch int, enabled *bool, zones *[]PrivacyMaskZone) (PrivacyMask, error) {
	return c.isapi.SetPrivacyMask(ctx, ch, enabled, zones)
}
