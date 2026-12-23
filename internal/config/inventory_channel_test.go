package config

import "testing"

func TestDeviceResolveChannel(t *testing.T) {
	cases := []struct {
		name string
		dev  Device
		req  int
		want int
	}{
		{
			name: "standalone_ipc_default",
			dev:  Device{ID: "192.168.1.170:37777", Host: "192.168.1.170"},
			req:  0,
			want: 0,
		},
		{
			name: "virtual_nvr_channel_23_omitted_or_zero",
			dev:  Device{ID: "192.168.1.73:37777_c23", Host: "192.168.1.73", NVRChannel: 23},
			req:  0,
			want: 22,
		},
		{
			name: "virtual_nvr_channel_23_explicit_nonzero",
			dev:  Device{ID: "192.168.1.73:37777_c23", Host: "192.168.1.73", NVRChannel: 23},
			req:  10,
			want: 10,
		},
		{
			name: "virtual_nvr_channel_1",
			dev:  Device{ID: "192.168.1.73:37777_c1", Host: "192.168.1.73", NVRChannel: 1},
			req:  0,
			want: 0,
		},
		{
			name: "parent_nvr_keeps_channel_0",
			dev:  Device{ID: "192.168.1.73:37777", Host: "192.168.1.73", IsNVR: true, NVRChannel: 23},
			req:  0,
			want: 0,
		},
		{
			name: "linked_standalone_ipc_uses_own_channel_0",
			dev:  Device{ID: "192.168.1.170:37777", Host: "192.168.1.170", NVRID: "192.168.1.73:37777", NVRChannel: 23},
			req:  0,
			want: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.dev.ResolveChannel(tc.req); got != tc.want {
				t.Fatalf("ResolveChannel(%d) = %d, want %d", tc.req, got, tc.want)
			}
		})
	}
}
