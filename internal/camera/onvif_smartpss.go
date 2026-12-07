package camera

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// Compile-time interface conformance checks for all 4 ONVIF-supported SmartPSS /
// NVR capability interfaces on *onvifCamera.
var (
	_ PTZPresetManager      = (*onvifCamera)(nil)
	_ UsersSessionsManager  = (*onvifCamera)(nil)
	_ NVRChannelManager     = (*onvifCamera)(nil)
	_ SystemTelemetryDevice = (*onvifCamera)(nil)
)

// ============================================================================
// 1. PTZPresetManager (PTZ.GetPresets filtering placeholder Nousd* slots)
// ============================================================================

func (o *onvifCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := o.onvifChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := o.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapONVIFErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for i, p := range presets {
		idx := p.Index
		if idx <= 0 {
			idx = i + 1
		}
		out = append(out, PTZPresetInfo{
			Index:   idx,
			Name:    p.Name,
			Pan:     p.Pan,
			Tilt:    p.Tilt,
			Zoom:    p.Zoom,
			Enabled: true,
		})
	}
	return out, nil
}

// ============================================================================
// 2. UsersSessionsManager (Device.GetUsers / CreateUsers / DeleteUsers; ZERO secrets)
// ============================================================================

func (o *onvifCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	users, err := o.client.GetUsers(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapONVIFErr("GetUsers", err)
	}
	outUsers := make([]dahua.DeviceUserInfo, 0, len(users))
	for i, u := range users {
		outUsers = append(outUsers, dahua.DeviceUserInfo{
			ID:       i + 1,
			Name:     u.Username,
			Group:    u.UserLevel,
			Reserved: strings.EqualFold(u.UserLevel, "Administrator"),
			Sharable: true,
		})
	}
	return UsersSessionsInfo{
		AuthorityLimited: true,
		DeniedMethods:    []string{"ActiveSessions", "UserGroups"},
		Users:            outUsers,
		Groups:           []dahua.DeviceUserGroup{},
		Sessions:         []dahua.ActiveUserSession{},
	}, nil
}

func (o *onvifCamera) KickSession(_ context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("onvif KickSession: sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	return fmt.Errorf("onvif: kicking active client sessions is not supported by ONVIF specification: %w", ErrUnsupported)
}

func (o *onvifCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return fmt.Errorf("onvif ManageUser: username is required: %w", ErrInvalidParam)
	}
	switch action {
	case "create":
		if req.Password == "" {
			return fmt.Errorf("onvif ManageUser: credential is required to create a user: %w", ErrInvalidParam)
		}
		return wrapONVIFErr("CreateUsers", o.client.CreateUsers(ctx, name, req.Password, req.Group))
	case "delete":
		return wrapONVIFErr("DeleteUsers", o.client.DeleteUsers(ctx, name))
	default:
		return fmt.Errorf("onvif ManageUser: action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 3. NVRChannelManager (Read-Only Multi-VideoSource Roster; Manage -> ErrUnsupported)
// ============================================================================

func (o *onvifCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	topo, err := o.client.DiscoverTopology(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapONVIFErr("DiscoverTopology", err)
	}
	rcs, _ := o.GetRemoteDevices(ctx)
	nameByCh := make(map[int]string, len(rcs))
	for _, rc := range rcs {
		nameByCh[rc.Channel] = rc.Name
	}

	out := NVRChannelsLiveInfo{
		TotalChannels:  len(topo),
		ActiveChannels: len(topo),
		CurRemote:      len(topo),
		Channels:       make([]NVRChannelLiveInfo, 0, len(topo)),
	}
	for _, ch := range topo {
		nm := nameByCh[ch.Channel]
		if nm == "" {
			nm = fmt.Sprintf("Channel %02d", ch.Channel+1)
		}
		br := 0
		if len(ch.Streams) > 0 {
			br = ch.Streams[0].BitrateKbps
		}
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:     ch.Channel,
			DeviceID:    strconv.Itoa(ch.Channel + 1),
			Name:        nm,
			IP:          o.device.Host,
			Port:        o.client.Port(),
			RTSPPort:    o.client.RTSPPort(),
			Protocol:    "ONVIF",
			Vendor:      "ONVIF",
			Enable:      true,
			Status:      "Connected",
			Online:      true,
			BitRateKbps: br,
		})
	}
	return out, nil
}

func (o *onvifCamera) DiscoverNVRCameras(_ context.Context, _, _ string, _ int) ([]NVRDiscoveredCamera, error) {
	return nil, fmt.Errorf("onvif: LAN camera discovery on NVR is not supported over generic ONVIF: %w", ErrUnsupported)
}

func (o *onvifCamera) ManageNVRChannel(_ context.Context, _ NVRChannelManageRequest) error {
	return fmt.Errorf("onvif: adding/editing/deleting NVR channels is not supported over generic ONVIF: %w", ErrUnsupported)
}

// ============================================================================
// 4. SystemTelemetryDevice (Device.GetDeviceInformation + GetSystemDateAndTime)
// ============================================================================

func (o *onvifCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	info, err := o.client.GetDeviceInformation(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapONVIFErr("GetDeviceInformation", err)
	}
	hasRTC := false
	if dt, derr := o.client.GetSystemDateAndTime(ctx); derr == nil && (!dt.UTCTime.IsZero() || !dt.LocalTime.IsZero()) {
		hasRTC = true
	}
	devType := strings.TrimSpace(strings.TrimSpace(info.Manufacturer) + " " + strings.TrimSpace(info.Model))
	if devType == "" {
		devType = info.Model
	}
	return SystemTelemetryInfo{
		CPUUsagePercent:   0,
		MemoryTotalMB:     0,
		MemoryFreeMB:      0,
		MemoryUsedMB:      0,
		MemoryUsedPercent: 0,
		UptimeSeconds:     0,
		SerialNumber:      info.SerialNumber,
		DeviceType:        devType,
		FirmwareVersion:   info.FirmwareVersion,
		Processor:         info.HardwareID,
		HasRTC:            hasRTC,
		AuthorityLimited:  true,
	}, nil
}
