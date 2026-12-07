package hik

import (
	"context"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// ImageConfig re-exports isapi.ImageConfig so callers in internal/camera do
// not need to depend on internal/isapi directly for picture operations.
type ImageConfig = isapi.ImageConfig

// ImageUpdate re-exports isapi.ImageUpdate.
type ImageUpdate = isapi.ImageUpdate

// GetImageChannel reads picture/color/ISP settings for a 1-based channel via
// /ISAPI/Image/channels/{ch} (or its individual sub-resources).
func (c *Client) GetImageChannel(ctx context.Context, ch int) (*ImageConfig, error) {
	return c.isapi.GetImageChannel(ctx, ch)
}

// UpdateImageChannel applies a partial read-modify-write image update for a
// 1-based channel via /ISAPI/Image/channels/{ch} (with sub-resource fallback).
func (c *Client) UpdateImageChannel(ctx context.Context, ch int, upd ImageUpdate) error {
	return c.isapi.UpdateImageChannel(ctx, ch, upd)
}
