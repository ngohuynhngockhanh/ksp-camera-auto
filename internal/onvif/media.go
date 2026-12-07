package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Resolution represents a video resolution in pixels.
type Resolution struct {
	Width  int
	Height int
}

// IntRange represents an inclusive [Min, Max] integer range.
type IntRange struct {
	Min int
	Max int
}

// FloatRange represents an inclusive [Min, Max] floating-point range.
type FloatRange struct {
	Min float64
	Max float64
}

// Point represents one normalized ONVIF coordinate in [-1.0, 1.0].
type Point struct {
	X float64
	Y float64
}

// StreamSlot describes one resolved video/audio stream profile within a channel.
type StreamSlot struct {
	StreamIndex         int // 0=main, 1=sub1, 2=sub2...
	ProfileToken        string
	ProfileName         string
	VideoEncoderToken   string
	VideoEncoderName    string
	AudioEncoderToken   string
	Encoding            string // normalized: "H.265", "H.264", "MJPEG"
	RawEncoding         string // raw ONVIF wire value: "H265", "H264", "JPEG"
	Profile             string // e.g. "Main", "High", "Baseline"
	Width               int
	Height              int
	FPS                 int
	RawFPS              float64
	BitrateKbps         int
	ConstantBitRate     bool
	HasCBRAttr          bool
	GOP                 int
	Quality             float64
	UseCount            int
	SessionTimeout      string
	GuaranteedFrameRate string
	AudioCodec          string // normalized: "G.711U", "G.711A", "AAC"
	AudioRawCodec       string
	AudioBitrate        int
	AudioSampleRate     int
	AudioEnabled        bool
	FromMedia2          bool
}

// ChannelTopology represents one logical camera / NVR channel grouped dynamically
// by VideoSourceConfiguration.SourceToken (never assuming numeric token formats).
type ChannelTopology struct {
	Channel                int // 0-based channel index
	VideoSourceToken       string
	VideoSourceConfigToken string
	AudioSourceToken       string
	AudioEncoderToken      string
	PTZConfigToken         string
	PTZNodeToken           string
	RecordingToken         string
	Name                   string
	Streams                []StreamSlot
}

// VideoSource represents one entry from Media1.GetVideoSources, including any
// embedded <tt:Imaging> settings (used as fallback merge for HeroSpeed/OEM IPCs).
type VideoSource struct {
	Token      string
	Framerate  float64
	Width      int
	Height     int
	Imaging    *ImagingSettings
}

// VideoEncoderConfig represents one video encoder configuration (Media2 or Media1).
type VideoEncoderConfig struct {
	Token               string
	Name                string
	UseCount            int
	Encoding            string // normalized
	RawEncoding         string
	Profile             string
	Width               int
	Height              int
	FPS                 float64
	BitrateKbps         int
	ConstantBitRate     bool
	HasCBRAttr          bool
	GovLength           int
	Quality             float64
	SessionTimeout      string
	GuaranteedFrameRate string
	FromMedia2          bool
}

// VideoCodecOption holds encoder options for one codec (H.264, H.265, MJPEG).
type VideoCodecOption struct {
	Encoding       string
	RawEncoding    string
	Profiles       []string
	Resolutions    []Resolution
	FrameRates     []float64
	MinFPS         int
	MaxFPS         int
	GovLengthRange IntRange
	BitrateRange   IntRange
	QualityRange   IntRange
	CBRSupported   bool
}

// VideoEncoderOptions aggregates Media2/Media1 GetVideoEncoderConfigurationOptions.
type VideoEncoderOptions struct {
	ConfigToken string
	Codecs      []string
	Resolutions []Resolution
	MinFPS      int
	MaxFPS      int
	GovLength   IntRange
	Bitrate     IntRange
	ByCodec     []VideoCodecOption
}

// VideoEncoderUpdate carries partial updates for SetVideoEncoderConfiguration.
type VideoEncoderUpdate struct {
	Encoding    *string // "H.265" | "H265" | "H.264" | "H264" | "MJPEG" | "JPEG"
	Profile     *string
	Width       *int
	Height      *int
	FPS         *float64
	BitrateKbps *int
	ConstantBR  *bool
	GovLength   *int
	Quality     *float64
}

// AudioEncoderConfig represents one Media2/Media1 audio encoder configuration.
type AudioEncoderConfig struct {
	Token       string
	Name        string
	UseCount    int
	Encoding    string // normalized: "G.711U", "G.711A", "AAC"
	RawEncoding string // wire value: "PCMU", "PCMA", "G711", "AAC"
	Bitrate     int
	SampleRate  int
	FromMedia2  bool
}

// AudioEncoderOption represents one supported audio codec option.
type AudioEncoderOption struct {
	Encoding    string
	RawEncoding string
	Bitrates    []int
	SampleRates []int
}

// AudioEncoderUpdate carries partial updates for SetAudioEncoderConfiguration.
type AudioEncoderUpdate struct {
	Encoding   *string
	Bitrate    *int
	SampleRate *int
}

// OSD represents one Media2/Media1 OSD entry.
type OSD struct {
	Token            string
	VideoSourceToken string // VideoSourceConfigurationToken
	Type             string // "Text" | "Image" | "Extended"
	TextType         string // "Plain" | "Date" | "Time" | "DateAndTime"
	PlainText        string
	DateFormat       string
	TimeFormat       string
	FontSize         int
	PositionType     string // "UpperLeft" | "UpperRight" | "LowerLeft" | "LowerRight" | "Custom"
	PosX             float64
	PosY             float64
}

// OSDOptions summarizes GetOSDOptions capabilities.
type OSDOptions struct {
	MaxTotal        int
	MaxPlainText    int
	MaxDateAndTime  int
	PositionOptions []string
	TextTypes       []string
	DateFormats     []string
	TimeFormats     []string
	FontSizeRange   IntRange
}

// Mask represents one ONVIF Media2 Privacy Mask polygon.
// Coordinates follow the ONVIF normalized plane: X in [-1.0 (left) .. +1.0 (right)],
// Y in [+1.0 (TOP) .. -1.0 (BOTTOM)].
type Mask struct {
	Token              string
	ConfigurationToken string // VideoSourceConfigurationToken
	Polygon            []Point
	Type               string // "Color" | "Pixelated" | "Blurred" | "Mosaic"
	Enabled            bool
}

// MaskOptions summarizes tr2:GetMaskOptions capabilities for a channel.
type MaskOptions struct {
	MaxMasks        int
	MaxPoints       int
	Types           []string
	RectangleOnly   bool
	SingleColorOnly bool
}

// NormalizeVideoCodec maps ONVIF wire codec strings (H265/H264/JPEG) to canonical labels.
func NormalizeVideoCodec(enc string) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "H265", "H.265", "HEVC":
		return "H.265"
	case "H264", "H.264", "H264H", "H264B", "AVC":
		return "H.264"
	case "JPEG", "MJPEG", "MJPG":
		return "MJPEG"
	case "MPEG4", "MP4V":
		return "MPEG4"
	default:
		return strings.TrimSpace(enc)
	}
}

// DenormalizeVideoCodec maps canonical codec labels back to ONVIF wire tokens.
func DenormalizeVideoCodec(enc string) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "H.265", "H265", "HEVC":
		return "H265"
	case "H.264", "H264", "H264H", "H264B", "AVC":
		return "H264"
	case "MJPEG", "MJPG", "JPEG":
		return "JPEG"
	case "MPEG4", "MP4V":
		return "MPEG4"
	default:
		return strings.TrimSpace(enc)
	}
}

// NormalizeAudioCodec maps ONVIF audio encoding strings (PCMU/PCMA/G711/AAC) to canonical labels.
func NormalizeAudioCodec(enc string) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "AAC", "MPEG4-GENERIC", "MP4A-LATM", "MP4A":
		return "AAC"
	case "PCMU", "G711U", "G.711U", "ULAW", "MU-LAW":
		return "G.711U"
	case "PCMA", "G711A", "G.711A", "G711", "G.711", "ALAW":
		return "G.711A"
	case "G726":
		return "G.726"
	default:
		return strings.TrimSpace(enc)
	}
}

func denormalizeAudioCodec(enc, existingRaw string, media2 bool) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "AAC", "MPEG4-GENERIC", "MP4A-LATM":
		if strings.EqualFold(strings.TrimSpace(existingRaw), "MP4A-LATM") {
			return "MP4A-LATM"
		}
		return "AAC"
	case "G.711U", "G711U", "PCMU":
		if !media2 {
			return "G711"
		}
		return "PCMU"
	case "G.711A", "G711A", "PCMA":
		if !media2 || strings.EqualFold(strings.TrimSpace(existingRaw), "G711") {
			return "G711"
		}
		return "PCMA"
	case "G711", "G.711":
		return "G711"
	default:
		return strings.TrimSpace(enc)
	}
}

func parseIntSpaceList(s string) []int {
	var out []int
	for _, f := range strings.Fields(strings.TrimSpace(s)) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func parseFloatSpaceList(s string) []float64 {
	var out []float64
	for _, f := range strings.Fields(strings.TrimSpace(s)) {
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

var sourceNumRe = regexp.MustCompile(`(\d+)`)

func extractTrailingOrFirstNum(s string) (int, bool) {
	matches := sourceNumRe.FindAllString(s, -1)
	if len(matches) == 0 {
		return 0, false
	}
	// Prefer the first numeric group (e.g. VideoSource_2 -> 2, Profile_10_0 -> 10).
	if n, err := strconv.Atoi(matches[0]); err == nil {
		return n, true
	}
	return 0, false
}

// streamNameRank ranks profile/encoder token names when two streams have equal
// resolution so main/stream1/000 sorts before sub/second/third.
func streamNameRank(tokens ...string) int {
	joined := strings.ToLower(strings.Join(tokens, " "))
	switch {
	case strings.Contains(joined, "main") ||
		strings.Contains(joined, "major") ||
		strings.Contains(joined, "primary") ||
		strings.Contains(joined, "stream1") ||
		strings.Contains(joined, "stream_1") ||
		strings.Contains(joined, "000") ||
		strings.HasSuffix(strings.TrimSpace(tokens[0]), "_0"):
		return 0
	case strings.Contains(joined, "sub") ||
		strings.Contains(joined, "second") ||
		strings.Contains(joined, "minor") ||
		strings.Contains(joined, "stream2") ||
		strings.Contains(joined, "stream_2") ||
		strings.Contains(joined, "001") ||
		strings.HasSuffix(strings.TrimSpace(tokens[0]), "_1"):
		return 1
	case strings.Contains(joined, "third") ||
		strings.Contains(joined, "mobile") ||
		strings.Contains(joined, "stream3") ||
		strings.Contains(joined, "stream_3") ||
		strings.Contains(joined, "002") ||
		strings.HasSuffix(strings.TrimSpace(tokens[0]), "_2"):
		return 2
	default:
		return 3
	}
}

type rawProfile struct {
	Token                 string
	Name                  string
	VideoSourceToken      string
	VideoSourceCfgToken   string
	AudioSourceToken      string
	PTZConfigToken        string
	PTZNodeToken          string
	VideoEncoder          *VideoEncoderConfig
	AudioEncoder          *AudioEncoderConfig
	FromMedia2            bool
	Order                 int
}

func (c *Client) getProfilesMedia2(ctx context.Context) ([]rawProfile, error) {
	body := `<tr2:GetProfiles><tr2:Type>All</tr2:Type></tr2:GetProfiles>`
	data, err := c.callService(ctx, NSMedia2, body, true, false)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrUnsupported) {
			return nil, err
		}
		// Some Media2 servers reject <tr2:Type>All</tr2:Type>; retry bare GetProfiles.
		data2, err2 := c.callService(ctx, NSMedia2, `<tr2:GetProfiles/>`, true, false)
		if err2 != nil {
			return nil, err
		}
		data = data2
	}
	var env struct {
		Body struct {
			Resp struct {
				Profiles []struct {
					Token          string `xml:"token,attr"`
					Name           string `xml:"Name"`
					Configurations struct {
						VideoSource *struct {
							Token       string `xml:"token,attr"`
							SourceToken string `xml:"SourceToken"`
						} `xml:"VideoSource"`
						AudioSource *struct {
							Token       string `xml:"token,attr"`
							SourceToken string `xml:"SourceToken"`
						} `xml:"AudioSource"`
						VideoEncoder *struct {
							Token               string `xml:"token,attr"`
							GovLength           int    `xml:"GovLength,attr"`
							Profile             string `xml:"Profile,attr"`
							GuaranteedFrameRate string `xml:"GuaranteedFrameRate,attr"`
							Name                string `xml:"Name"`
							UseCount            int    `xml:"UseCount"`
							Encoding            string `xml:"Encoding"`
							Resolution          struct {
								Width  int `xml:"Width"`
								Height int `xml:"Height"`
							} `xml:"Resolution"`
							RateControl struct {
								CBR          string  `xml:"ConstantBitRate,attr"`
								FrameRate    float64 `xml:"FrameRateLimit"`
								BitrateLimit int     `xml:"BitrateLimit"`
							} `xml:"RateControl"`
							Quality float64 `xml:"Quality"`
						} `xml:"VideoEncoder"`
						AudioEncoder *struct {
							Token      string `xml:"token,attr"`
							Name       string `xml:"Name"`
							UseCount   int    `xml:"UseCount"`
							Encoding   string `xml:"Encoding"`
							Bitrate    int    `xml:"Bitrate"`
							SampleRate int    `xml:"SampleRate"`
						} `xml:"AudioEncoder"`
						PTZ *struct {
							Token     string `xml:"token,attr"`
							NodeToken string `xml:"NodeToken"`
						} `xml:"PTZ"`
					} `xml:"Configurations"`
				} `xml:"Profiles"`
			} `xml:"GetProfilesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif Media2.GetProfiles decode: %w", err)
	}
	out := make([]rawProfile, 0, len(env.Body.Resp.Profiles))
	for i, p := range env.Body.Resp.Profiles {
		rp := rawProfile{
			Token:      strings.TrimSpace(p.Token),
			Name:       strings.TrimSpace(p.Name),
			FromMedia2: true,
			Order:      i,
		}
		if p.Configurations.VideoSource != nil {
			rp.VideoSourceCfgToken = strings.TrimSpace(p.Configurations.VideoSource.Token)
			rp.VideoSourceToken = strings.TrimSpace(p.Configurations.VideoSource.SourceToken)
		}
		if p.Configurations.AudioSource != nil {
			rp.AudioSourceToken = strings.TrimSpace(p.Configurations.AudioSource.SourceToken)
			if rp.AudioSourceToken == "" {
				rp.AudioSourceToken = strings.TrimSpace(p.Configurations.AudioSource.Token)
			}
		}
		if p.Configurations.PTZ != nil {
			rp.PTZConfigToken = strings.TrimSpace(p.Configurations.PTZ.Token)
			rp.PTZNodeToken = strings.TrimSpace(p.Configurations.PTZ.NodeToken)
		}
		if ve := p.Configurations.VideoEncoder; ve != nil {
			rawEnc := strings.TrimSpace(ve.Encoding)
			rp.VideoEncoder = &VideoEncoderConfig{
				Token:               strings.TrimSpace(ve.Token),
				Name:                strings.TrimSpace(ve.Name),
				UseCount:            ve.UseCount,
				Encoding:            NormalizeVideoCodec(rawEnc),
				RawEncoding:         rawEnc,
				Profile:             strings.TrimSpace(ve.Profile),
				Width:               ve.Resolution.Width,
				Height:              ve.Resolution.Height,
				FPS:                 ve.RateControl.FrameRate,
				BitrateKbps:         ve.RateControl.BitrateLimit,
				ConstantBitRate:     strings.EqualFold(strings.TrimSpace(ve.RateControl.CBR), "true"),
				HasCBRAttr:          strings.TrimSpace(ve.RateControl.CBR) != "",
				GovLength:           ve.GovLength,
				Quality:             ve.Quality,
				GuaranteedFrameRate: strings.TrimSpace(ve.GuaranteedFrameRate),
				FromMedia2:          true,
			}
		}
		if ae := p.Configurations.AudioEncoder; ae != nil {
			rawAud := strings.TrimSpace(ae.Encoding)
			rp.AudioEncoder = &AudioEncoderConfig{
				Token:       strings.TrimSpace(ae.Token),
				Name:        strings.TrimSpace(ae.Name),
				UseCount:    ae.UseCount,
				Encoding:    NormalizeAudioCodec(rawAud),
				RawEncoding: rawAud,
				Bitrate:     ae.Bitrate,
				SampleRate:  ae.SampleRate,
				FromMedia2:  true,
			}
		}
		out = append(out, rp)
	}
	return out, nil
}

func (c *Client) getProfilesMedia1(ctx context.Context) ([]rawProfile, error) {
	data, err := c.callService(ctx, NSMedia1, `<trt:GetProfiles/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Profiles []struct {
					Token       string `xml:"token,attr"`
					Name        string `xml:"Name"`
					VideoSource *struct {
						Token       string `xml:"token,attr"`
						SourceToken string `xml:"SourceToken"`
					} `xml:"VideoSourceConfiguration"`
					AudioSource *struct {
						Token       string `xml:"token,attr"`
						SourceToken string `xml:"SourceToken"`
					} `xml:"AudioSourceConfiguration"`
					VideoEncoder *struct {
						Token      string `xml:"token,attr"`
						Name       string `xml:"Name"`
						UseCount   int    `xml:"UseCount"`
						Encoding   string `xml:"Encoding"`
						Resolution struct {
							Width  int `xml:"Width"`
							Height int `xml:"Height"`
						} `xml:"Resolution"`
						Quality     float64 `xml:"Quality"`
						RateControl struct {
							FrameRateLimit   float64 `xml:"FrameRateLimit"`
							EncodingInterval int     `xml:"EncodingInterval"`
							BitrateLimit     int     `xml:"BitrateLimit"`
						} `xml:"RateControl"`
						H264 *struct {
							GovLength   int    `xml:"GovLength"`
							H264Profile string `xml:"H264Profile"`
						} `xml:"H264"`
						MPEG4 *struct {
							GovLength    int    `xml:"GovLength"`
							Mpeg4Profile string `xml:"Mpeg4Profile"`
						} `xml:"MPEG4"`
						SessionTimeout string `xml:"SessionTimeout"`
					} `xml:"VideoEncoderConfiguration"`
					AudioEncoder *struct {
						Token      string `xml:"token,attr"`
						Name       string `xml:"Name"`
						UseCount   int    `xml:"UseCount"`
						Encoding   string `xml:"Encoding"`
						Bitrate    int    `xml:"Bitrate"`
						SampleRate int    `xml:"SampleRate"`
					} `xml:"AudioEncoderConfiguration"`
					PTZ *struct {
						Token     string `xml:"token,attr"`
						NodeToken string `xml:"NodeToken"`
					} `xml:"PTZConfiguration"`
				} `xml:"Profiles"`
			} `xml:"GetProfilesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif Media1.GetProfiles decode: %w", err)
	}
	out := make([]rawProfile, 0, len(env.Body.Resp.Profiles))
	for i, p := range env.Body.Resp.Profiles {
		rp := rawProfile{
			Token:      strings.TrimSpace(p.Token),
			Name:       strings.TrimSpace(p.Name),
			FromMedia2: false,
			Order:      i,
		}
		if p.VideoSource != nil {
			rp.VideoSourceCfgToken = strings.TrimSpace(p.VideoSource.Token)
			rp.VideoSourceToken = strings.TrimSpace(p.VideoSource.SourceToken)
		}
		if p.AudioSource != nil {
			rp.AudioSourceToken = strings.TrimSpace(p.AudioSource.SourceToken)
			if rp.AudioSourceToken == "" {
				rp.AudioSourceToken = strings.TrimSpace(p.AudioSource.Token)
			}
		}
		if p.PTZ != nil {
			rp.PTZConfigToken = strings.TrimSpace(p.PTZ.Token)
			rp.PTZNodeToken = strings.TrimSpace(p.PTZ.NodeToken)
		}
		if ve := p.VideoEncoder; ve != nil {
			rawEnc := strings.TrimSpace(ve.Encoding)
			gov := 0
			prof := ""
			if ve.H264 != nil {
				gov = ve.H264.GovLength
				prof = strings.TrimSpace(ve.H264.H264Profile)
			} else if ve.MPEG4 != nil {
				gov = ve.MPEG4.GovLength
				prof = strings.TrimSpace(ve.MPEG4.Mpeg4Profile)
			}
			rp.VideoEncoder = &VideoEncoderConfig{
				Token:          strings.TrimSpace(ve.Token),
				Name:           strings.TrimSpace(ve.Name),
				UseCount:       ve.UseCount,
				Encoding:       NormalizeVideoCodec(rawEnc),
				RawEncoding:    rawEnc,
				Profile:        prof,
				Width:          ve.Resolution.Width,
				Height:         ve.Resolution.Height,
				FPS:            ve.RateControl.FrameRateLimit,
				BitrateKbps:    ve.RateControl.BitrateLimit,
				GovLength:      gov,
				Quality:        ve.Quality,
				SessionTimeout: strings.TrimSpace(ve.SessionTimeout),
				FromMedia2:     false,
			}
		}
		if ae := p.AudioEncoder; ae != nil {
			rawAud := strings.TrimSpace(ae.Encoding)
			rp.AudioEncoder = &AudioEncoderConfig{
				Token:       strings.TrimSpace(ae.Token),
				Name:        strings.TrimSpace(ae.Name),
				UseCount:    ae.UseCount,
				Encoding:    NormalizeAudioCodec(rawAud),
				RawEncoding: rawAud,
				Bitrate:     ae.Bitrate,
				SampleRate:  ae.SampleRate,
				FromMedia2:  false,
			}
		}
		out = append(out, rp)
	}
	return out, nil
}

// GetVideoEncoderConfigurations fetches all video encoder configurations using
// Media2 first (which accurately exposes H.265, GovLength, Profile, and
// ConstantBitRate), falling back to Media1.
func (c *Client) GetVideoEncoderConfigurations(ctx context.Context) ([]VideoEncoderConfig, error) {
	if cfgs, err := c.getVideoEncoderConfigsMedia2(ctx); err == nil && len(cfgs) > 0 {
		return cfgs, nil
	} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
		return nil, err
	}
	return c.getVideoEncoderConfigsMedia1(ctx)
}

func (c *Client) getVideoEncoderConfigsMedia2(ctx context.Context) ([]VideoEncoderConfig, error) {
	data, err := c.callService(ctx, NSMedia2, `<tr2:GetVideoEncoderConfigurations/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []struct {
					Token               string `xml:"token,attr"`
					GovLength           int    `xml:"GovLength,attr"`
					Profile             string `xml:"Profile,attr"`
					GuaranteedFrameRate string `xml:"GuaranteedFrameRate,attr"`
					Name                string `xml:"Name"`
					UseCount            int    `xml:"UseCount"`
					Encoding            string `xml:"Encoding"`
					Resolution          struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"Resolution"`
					RateControl struct {
						CBR          string  `xml:"ConstantBitRate,attr"`
						FrameRate    float64 `xml:"FrameRateLimit"`
						BitrateLimit int     `xml:"BitrateLimit"`
					} `xml:"RateControl"`
					Quality float64 `xml:"Quality"`
				} `xml:"Configurations"`
			} `xml:"GetVideoEncoderConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif Media2.GetVideoEncoderConfigurations decode: %w", err)
	}
	out := make([]VideoEncoderConfig, 0, len(env.Body.Resp.Configs))
	for _, cfg := range env.Body.Resp.Configs {
		rawEnc := strings.TrimSpace(cfg.Encoding)
		out = append(out, VideoEncoderConfig{
			Token:               strings.TrimSpace(cfg.Token),
			Name:                strings.TrimSpace(cfg.Name),
			UseCount:            cfg.UseCount,
			Encoding:            NormalizeVideoCodec(rawEnc),
			RawEncoding:         rawEnc,
			Profile:             strings.TrimSpace(cfg.Profile),
			Width:               cfg.Resolution.Width,
			Height:              cfg.Resolution.Height,
			FPS:                 cfg.RateControl.FrameRate,
			BitrateKbps:         cfg.RateControl.BitrateLimit,
			ConstantBitRate:     strings.EqualFold(strings.TrimSpace(cfg.RateControl.CBR), "true"),
			HasCBRAttr:          strings.TrimSpace(cfg.RateControl.CBR) != "",
			GovLength:           cfg.GovLength,
			Quality:             cfg.Quality,
			GuaranteedFrameRate: strings.TrimSpace(cfg.GuaranteedFrameRate),
			FromMedia2:          true,
		})
	}
	return out, nil
}

func (c *Client) getVideoEncoderConfigsMedia1(ctx context.Context) ([]VideoEncoderConfig, error) {
	data, err := c.callService(ctx, NSMedia1, `<trt:GetVideoEncoderConfigurations/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []struct {
					Token      string `xml:"token,attr"`
					Name       string `xml:"Name"`
					UseCount   int    `xml:"UseCount"`
					Encoding   string `xml:"Encoding"`
					Resolution struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"Resolution"`
					Quality     float64 `xml:"Quality"`
					RateControl struct {
						FrameRateLimit float64 `xml:"FrameRateLimit"`
						BitrateLimit   int     `xml:"BitrateLimit"`
					} `xml:"RateControl"`
					H264 *struct {
						GovLength   int    `xml:"GovLength"`
						H264Profile string `xml:"H264Profile"`
					} `xml:"H264"`
					SessionTimeout string `xml:"SessionTimeout"`
				} `xml:"Configurations"`
			} `xml:"GetVideoEncoderConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif Media1.GetVideoEncoderConfigurations decode: %w", err)
	}
	out := make([]VideoEncoderConfig, 0, len(env.Body.Resp.Configs))
	for _, cfg := range env.Body.Resp.Configs {
		rawEnc := strings.TrimSpace(cfg.Encoding)
		gov, prof := 0, ""
		if cfg.H264 != nil {
			gov = cfg.H264.GovLength
			prof = strings.TrimSpace(cfg.H264.H264Profile)
		}
		out = append(out, VideoEncoderConfig{
			Token:          strings.TrimSpace(cfg.Token),
			Name:           strings.TrimSpace(cfg.Name),
			UseCount:       cfg.UseCount,
			Encoding:       NormalizeVideoCodec(rawEnc),
			RawEncoding:    rawEnc,
			Profile:        prof,
			Width:          cfg.Resolution.Width,
			Height:         cfg.Resolution.Height,
			FPS:            cfg.RateControl.FrameRateLimit,
			BitrateKbps:    cfg.RateControl.BitrateLimit,
			GovLength:      gov,
			Quality:        cfg.Quality,
			SessionTimeout: strings.TrimSpace(cfg.SessionTimeout),
			FromMedia2:     false,
		})
	}
	return out, nil
}

// GetAudioEncoderConfigurations queries Media2 first (which reports PCMU vs
// PCMA accurately), falling back to Media1.
func (c *Client) GetAudioEncoderConfigurations(ctx context.Context) ([]AudioEncoderConfig, error) {
	if cfgs, err := c.getAudioEncoderConfigsNS(ctx, NSMedia2, `<tr2:GetAudioEncoderConfigurations/>`, true); err == nil && len(cfgs) > 0 {
		return cfgs, nil
	} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
		return nil, err
	}
	return c.getAudioEncoderConfigsNS(ctx, NSMedia1, `<trt:GetAudioEncoderConfigurations/>`, false)
}

func (c *Client) getAudioEncoderConfigsNS(ctx context.Context, ns, body string, fromM2 bool) ([]AudioEncoderConfig, error) {
	data, err := c.callService(ctx, ns, body, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []struct {
					Token      string `xml:"token,attr"`
					Name       string `xml:"Name"`
					UseCount   int    `xml:"UseCount"`
					Encoding   string `xml:"Encoding"`
					Bitrate    int    `xml:"Bitrate"`
					SampleRate int    `xml:"SampleRate"`
				} `xml:"Configurations"`
			} `xml:"GetAudioEncoderConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetAudioEncoderConfigurations decode: %w", err)
	}
	out := make([]AudioEncoderConfig, 0, len(env.Body.Resp.Configs))
	for _, cfg := range env.Body.Resp.Configs {
		rawAud := strings.TrimSpace(cfg.Encoding)
		out = append(out, AudioEncoderConfig{
			Token:       strings.TrimSpace(cfg.Token),
			Name:        strings.TrimSpace(cfg.Name),
			UseCount:    cfg.UseCount,
			Encoding:    NormalizeAudioCodec(rawAud),
			RawEncoding: rawAud,
			Bitrate:     cfg.Bitrate,
			SampleRate:  cfg.SampleRate,
			FromMedia2:  fromM2,
		})
	}
	return out, nil
}

// DiscoverTopology builds and caches the device's dynamic VideoSource -> Streams
// topology graph. Uses Media2 first (accurate H.265/PCMU/CBR/GOP) with Media1
// fallback and merges Media2 encoder configs onto Media1 profiles when a device
// implements Media2 encoders alongside Media1 profiles.
func (c *Client) DiscoverTopology(ctx context.Context) ([]ChannelTopology, error) {
	c.mu.Lock()
	if c.topologyLoaded && len(c.topology) > 0 {
		cp := cloneTopology(c.topology)
		c.mu.Unlock()
		return cp, nil
	}
	c.mu.Unlock()

	_ = c.EnsureServices(ctx)

	var profiles []rawProfile
	var err error
	m2Profiles, m2Err := c.getProfilesMedia2(ctx)
	if m2Err == nil && len(m2Profiles) > 0 {
		profiles = m2Profiles
	} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
		return nil, m2Err
	} else {
		profiles, err = c.getProfilesMedia1(ctx)
		if err != nil {
			return nil, err
		}
	}

	// Enrich Media1 profiles (or partial Media2 profiles) with Media2
	// VideoEncoderConfigurations & AudioEncoderConfigurations when available,
	// so H.265 / GovLength / ConstantBitRate / PCMU are always accurate.
	needsVEnrich := false
	needsAEnrich := false
	for _, p := range profiles {
		if p.VideoEncoder == nil || !p.VideoEncoder.FromMedia2 {
			needsVEnrich = true
		}
		if p.AudioEncoder == nil || !p.AudioEncoder.FromMedia2 {
			needsAEnrich = true
		}
	}
	if needsVEnrich {
		if m2V, verr := c.getVideoEncoderConfigsMedia2(ctx); verr == nil && len(m2V) > 0 {
			byTok := make(map[string]VideoEncoderConfig, len(m2V))
			for _, cfg := range m2V {
				byTok[cfg.Token] = cfg
			}
			for i := range profiles {
				if profiles[i].VideoEncoder != nil {
					if m2Cfg, ok := byTok[profiles[i].VideoEncoder.Token]; ok {
						cp := m2Cfg
						profiles[i].VideoEncoder = &cp
						continue
					}
				}
				if i < len(m2V) && (profiles[i].VideoEncoder == nil || profiles[i].VideoEncoder.Width == m2V[i].Width && profiles[i].VideoEncoder.Height == m2V[i].Height) {
					cp := m2V[i]
					profiles[i].VideoEncoder = &cp
				}
			}
		}
	}
	if needsAEnrich {
		if m2A, aerr := c.getAudioEncoderConfigsNS(ctx, NSMedia2, `<tr2:GetAudioEncoderConfigurations/>`, true); aerr == nil && len(m2A) > 0 {
			byTok := make(map[string]AudioEncoderConfig, len(m2A))
			for _, cfg := range m2A {
				byTok[cfg.Token] = cfg
			}
			for i := range profiles {
				if profiles[i].AudioEncoder != nil {
					if m2Cfg, ok := byTok[profiles[i].AudioEncoder.Token]; ok {
						cp := m2Cfg
						profiles[i].AudioEncoder = &cp
						continue
					}
				}
				if len(m2A) == 1 && profiles[i].AudioEncoder != nil {
					cp := m2A[0]
					profiles[i].AudioEncoder = &cp
				}
			}
		}
	}

	if len(profiles) == 0 {
		return nil, fmt.Errorf("onvif DiscoverTopology: device returned 0 media profiles")
	}

	type group struct {
		key      string
		order    int
		topo     ChannelTopology
		rawSlots []struct {
			slot  StreamSlot
			order int
		}
	}
	groups := make(map[string]*group)
	var groupList []*group

	for _, p := range profiles {
		srcKey := p.VideoSourceToken
		if srcKey == "" {
			srcKey = p.VideoSourceCfgToken
		}
		if srcKey == "" {
			srcKey = "default"
		}
		g, exists := groups[srcKey]
		if !exists {
			g = &group{
				key:   srcKey,
				order: p.Order,
				topo: ChannelTopology{
					VideoSourceToken:       p.VideoSourceToken,
					VideoSourceConfigToken: p.VideoSourceCfgToken,
					AudioSourceToken:       p.AudioSourceToken,
					PTZConfigToken:         p.PTZConfigToken,
					PTZNodeToken:           p.PTZNodeToken,
				},
			}
			groups[srcKey] = g
			groupList = append(groupList, g)
		}
		if g.topo.VideoSourceToken == "" {
			g.topo.VideoSourceToken = p.VideoSourceToken
		}
		if g.topo.VideoSourceConfigToken == "" {
			g.topo.VideoSourceConfigToken = p.VideoSourceCfgToken
		}
		if g.topo.AudioSourceToken == "" {
			g.topo.AudioSourceToken = p.AudioSourceToken
		}
		if g.topo.PTZConfigToken == "" {
			g.topo.PTZConfigToken = p.PTZConfigToken
		}
		if g.topo.PTZNodeToken == "" {
			g.topo.PTZNodeToken = p.PTZNodeToken
		}
		if g.topo.AudioEncoderToken == "" && p.AudioEncoder != nil {
			g.topo.AudioEncoderToken = p.AudioEncoder.Token
		}

		slot := StreamSlot{
			ProfileToken: p.Token,
			ProfileName:  p.Name,
			FromMedia2:   p.FromMedia2,
		}
		if p.VideoEncoder != nil {
			ve := p.VideoEncoder
			slot.VideoEncoderToken = ve.Token
			slot.VideoEncoderName = ve.Name
			slot.Encoding = ve.Encoding
			slot.RawEncoding = ve.RawEncoding
			slot.Profile = ve.Profile
			slot.Width = ve.Width
			slot.Height = ve.Height
			slot.FPS = int(math.Round(ve.FPS))
			slot.RawFPS = ve.FPS
			slot.BitrateKbps = ve.BitrateKbps
			slot.ConstantBitRate = ve.ConstantBitRate
			slot.HasCBRAttr = ve.HasCBRAttr
			slot.GOP = ve.GovLength
			slot.Quality = ve.Quality
			slot.UseCount = ve.UseCount
			slot.SessionTimeout = ve.SessionTimeout
			slot.GuaranteedFrameRate = ve.GuaranteedFrameRate
			slot.FromMedia2 = ve.FromMedia2
		}
		if p.AudioEncoder != nil {
			ae := p.AudioEncoder
			slot.AudioEncoderToken = ae.Token
			slot.AudioCodec = ae.Encoding
			slot.AudioRawCodec = ae.RawEncoding
			slot.AudioBitrate = ae.Bitrate
			slot.AudioSampleRate = ae.SampleRate
			slot.AudioEnabled = ae.Encoding != ""
		}
		g.rawSlots = append(g.rawSlots, struct {
			slot  StreamSlot
			order int
		}{slot: slot, order: p.Order})
	}

	// Deterministic channel ordering: if ALL groups carry distinct numeric IDs
	// (e.g. NVR VideoSource_1..VideoSource_16), sort numerically; otherwise keep
	// discovery order.
	allNumeric := len(groupList) > 1
	numByKey := make(map[string]int, len(groupList))
	seenNum := make(map[int]bool, len(groupList))
	if allNumeric {
		for _, g := range groupList {
			n, ok := extractTrailingOrFirstNum(g.key)
			if !ok || seenNum[n] {
				allNumeric = false
				break
			}
			seenNum[n] = true
			numByKey[g.key] = n
		}
	}
	if allNumeric {
		sort.Slice(groupList, func(i, j int) bool {
			return numByKey[groupList[i].key] < numByKey[groupList[j].key]
		})
	} else {
		sort.Slice(groupList, func(i, j int) bool {
			return groupList[i].order < groupList[j].order
		})
	}

	out := make([]ChannelTopology, 0, len(groupList))
	for chIdx, g := range groupList {
		sort.SliceStable(g.rawSlots, func(i, j int) bool {
			a, b := g.rawSlots[i].slot, g.rawSlots[j].slot
			areaA := a.Width * a.Height
			areaB := b.Width * b.Height
			if areaA != areaB {
				return areaA > areaB
			}
			rA := streamNameRank(a.ProfileToken, a.ProfileName, a.VideoEncoderToken)
			rB := streamNameRank(b.ProfileToken, b.ProfileName, b.VideoEncoderToken)
			if rA != rB {
				return rA < rB
			}
			return g.rawSlots[i].order < g.rawSlots[j].order
		})
		g.topo.Channel = chIdx
		g.topo.Streams = make([]StreamSlot, 0, len(g.rawSlots))
		for sIdx, rs := range g.rawSlots {
			sl := rs.slot
			sl.StreamIndex = sIdx
			g.topo.Streams = append(g.topo.Streams, sl)
		}
		if g.topo.VideoSourceToken == "" && g.topo.VideoSourceConfigToken != "" {
			g.topo.VideoSourceToken = g.topo.VideoSourceConfigToken
		}
		out = append(out, g.topo)
	}

	c.mu.Lock()
	c.topology = cloneTopology(out)
	c.topologyLoaded = true
	c.mu.Unlock()
	return out, nil
}

func cloneTopology(in []ChannelTopology) []ChannelTopology {
	out := make([]ChannelTopology, len(in))
	for i, ch := range in {
		ch.Streams = append([]StreamSlot(nil), ch.Streams...)
		out[i] = ch
	}
	return out
}

// ResolveChannel returns the ChannelTopology for 0-based channel index ch0.
func (c *Client) ResolveChannel(ctx context.Context, ch0 int) (ChannelTopology, error) {
	if ch0 < 0 {
		return ChannelTopology{}, fmt.Errorf("%w: channel %d must be >= 0", ErrInvalidParam, ch0)
	}
	topo, err := c.DiscoverTopology(ctx)
	if err != nil {
		return ChannelTopology{}, err
	}
	if ch0 >= len(topo) {
		return ChannelTopology{}, fmt.Errorf("%w: channel %d out of range (device has %d channel(s))", ErrInvalidParam, ch0, len(topo))
	}
	return topo[ch0], nil
}

// ResolveStream returns the ChannelTopology and StreamSlot for (ch0, stream).
func (c *Client) ResolveStream(ctx context.Context, ch0, stream int) (ChannelTopology, StreamSlot, error) {
	ch, err := c.ResolveChannel(ctx, ch0)
	if err != nil {
		return ChannelTopology{}, StreamSlot{}, err
	}
	if stream < 0 {
		stream = 0
	}
	if stream < len(ch.Streams) {
		return ch, ch.Streams[stream], nil
	}
	if len(ch.Streams) == 0 {
		return ch, StreamSlot{}, fmt.Errorf("onvif: channel %d has no streams", ch0)
	}
	return ch, StreamSlot{}, fmt.Errorf("%w: stream %d not available on channel %d (count=%d)", ErrInvalidParam, stream, ch0, len(ch.Streams))
}

// GetVideoSources queries Media1.GetVideoSources (including any embedded
// Imaging block used as a fallback enrichment source).
func (c *Client) GetVideoSources(ctx context.Context) ([]VideoSource, error) {
	data, err := c.callService(ctx, NSMedia1, `<trt:GetVideoSources/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Sources []struct {
					Token      string  `xml:"token,attr"`
					Framerate  float64 `xml:"Framerate"`
					Resolution struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"Resolution"`
					Imaging *xmlImagingSettings `xml:"Imaging"`
				} `xml:"VideoSources"`
			} `xml:"GetVideoSourcesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetVideoSources decode: %w", err)
	}
	out := make([]VideoSource, 0, len(env.Body.Resp.Sources))
	for _, s := range env.Body.Resp.Sources {
		tok := strings.TrimSpace(s.Token)
		if tok == "" {
			continue
		}
		vs := VideoSource{
			Token:     tok,
			Framerate: s.Framerate,
			Width:     s.Resolution.Width,
			Height:    s.Resolution.Height,
		}
		if s.Imaging != nil {
			img := s.Imaging.toImagingSettings(tok)
			vs.Imaging = &img
		}
		out = append(out, vs)
	}
	return out, nil
}

// GetVideoEncoderConfigurationOptions queries Media2 first (which exposes both
// H264 & H265 options, discrete FrameRatesSupported, GovLengthRange, and
// BitrateRange), falling back seamlessly to Media1.
func (c *Client) GetVideoEncoderConfigurationOptions(ctx context.Context, ch0, stream int) (VideoEncoderOptions, error) {
	_, slot, err := c.ResolveStream(ctx, ch0, stream)
	if err != nil {
		return VideoEncoderOptions{}, err
	}

	if opts, m2Err := c.getVideoEncoderOptionsMedia2(ctx, slot.VideoEncoderToken, slot.ProfileToken); m2Err == nil {
		return opts, nil
	} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
		return VideoEncoderOptions{}, m2Err
	}

	return c.getVideoEncoderOptionsMedia1(ctx, slot.VideoEncoderToken, slot.ProfileToken)
}

func (c *Client) getVideoEncoderOptionsMedia2(ctx context.Context, cfgToken, profToken string) (VideoEncoderOptions, error) {
	var body string
	if cfgToken != "" {
		body = fmt.Sprintf(`<tr2:GetVideoEncoderConfigurationOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetVideoEncoderConfigurationOptions>`, xmlEscapeText(cfgToken))
	} else if profToken != "" {
		body = fmt.Sprintf(`<tr2:GetVideoEncoderConfigurationOptions><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetVideoEncoderConfigurationOptions>`, xmlEscapeText(profToken))
	} else {
		body = `<tr2:GetVideoEncoderConfigurationOptions/>`
	}
	data, err := c.callService(ctx, NSMedia2, body, true, false)
	if err != nil && !errors.Is(err, ErrAuthFailed) && !errors.Is(err, ErrAccountLocked) && !errors.Is(err, ErrUnsupported) && profToken != "" && cfgToken != "" {
		body2 := fmt.Sprintf(`<tr2:GetVideoEncoderConfigurationOptions><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetVideoEncoderConfigurationOptions>`, xmlEscapeText(profToken))
		if data2, err2 := c.callService(ctx, NSMedia2, body2, true, false); err2 == nil {
			data, err = data2, nil
		}
	}
	if err != nil {
		return VideoEncoderOptions{}, err
	}

	var env struct {
		Body struct {
			Resp struct {
				Options []struct {
					GovLengthAttr       string `xml:"GovLengthRange,attr"`
					FrameRatesAttr      string `xml:"FrameRatesSupported,attr"`
					ProfilesAttr        string `xml:"ProfilesSupported,attr"`
					ConstantBitRateAttr string `xml:"ConstantBitRateSupported,attr"`
					Encoding            string `xml:"Encoding"`
					ProfilesElem        string `xml:"ProfilesSupported"`
					FrameRatesElem      string `xml:"FrameRatesSupported"`
					GovLengthElem       struct {
						Min int `xml:"Min"`
						Max int `xml:"Max"`
					} `xml:"GovLengthRange"`
					FrameRateRange struct {
						Min float64 `xml:"Min"`
						Max float64 `xml:"Max"`
					} `xml:"FrameRateRange"`
					Resolutions []struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"ResolutionsAvailable"`
					QualityRange struct {
						Min float64 `xml:"Min"`
						Max float64 `xml:"Max"`
					} `xml:"QualityRange"`
					BitrateRange struct {
						Min int `xml:"Min"`
						Max int `xml:"Max"`
					} `xml:"BitrateRange"`
				} `xml:"Options"`
			} `xml:"GetVideoEncoderConfigurationOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return VideoEncoderOptions{}, fmt.Errorf("onvif Media2.GetVideoEncoderConfigurationOptions decode: %w", err)
	}
	if len(env.Body.Resp.Options) == 0 {
		return VideoEncoderOptions{}, fmt.Errorf("onvif Media2.GetVideoEncoderConfigurationOptions empty")
	}

	out := VideoEncoderOptions{ConfigToken: cfgToken}
	codecSeen := make(map[string]bool)
	resSeen := make(map[Resolution]bool)

	for _, o := range env.Body.Resp.Options {
		rawEnc := strings.TrimSpace(o.Encoding)
		normEnc := NormalizeVideoCodec(rawEnc)

		profStr := strings.TrimSpace(o.ProfilesAttr)
		if profStr == "" {
			profStr = strings.TrimSpace(o.ProfilesElem)
		}
		var profiles []string
		if profStr != "" {
			profiles = strings.Fields(profStr)
		}

		govRange := IntRange{Min: o.GovLengthElem.Min, Max: o.GovLengthElem.Max}
		if govNums := parseIntSpaceList(o.GovLengthAttr); len(govNums) >= 2 {
			govRange.Min = govNums[0]
			govRange.Max = govNums[len(govNums)-1]
		} else if len(govNums) == 1 && govRange.Max == 0 {
			govRange.Min, govRange.Max = govNums[0], govNums[0]
		}

		fpsStr := strings.TrimSpace(o.FrameRatesAttr)
		if fpsStr == "" {
			fpsStr = strings.TrimSpace(o.FrameRatesElem)
		}
		fpsList := parseFloatSpaceList(fpsStr)
		minFPS, maxFPS := 0, 0
		for _, f := range fpsList {
			fi := int(math.Round(f))
			if fi <= 0 {
				continue
			}
			if minFPS == 0 || fi < minFPS {
				minFPS = fi
			}
			if fi > maxFPS {
				maxFPS = fi
			}
		}
		if maxFPS == 0 && o.FrameRateRange.Max > 0 {
			minFPS = int(math.Round(o.FrameRateRange.Min))
			maxFPS = int(math.Round(o.FrameRateRange.Max))
		}

		var resList []Resolution
		for _, r := range o.Resolutions {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			res := Resolution{Width: r.Width, Height: r.Height}
			resList = append(resList, res)
			if !resSeen[res] {
				resSeen[res] = true
				out.Resolutions = append(out.Resolutions, res)
			}
		}

		opt := VideoCodecOption{
			Encoding:       normEnc,
			RawEncoding:    rawEnc,
			Profiles:       profiles,
			Resolutions:    resList,
			FrameRates:     fpsList,
			MinFPS:         minFPS,
			MaxFPS:         maxFPS,
			GovLengthRange: govRange,
			BitrateRange:   IntRange{Min: o.BitrateRange.Min, Max: o.BitrateRange.Max},
			QualityRange:   IntRange{Min: int(math.Round(o.QualityRange.Min)), Max: int(math.Round(o.QualityRange.Max))},
			CBRSupported:   strings.EqualFold(strings.TrimSpace(o.ConstantBitRateAttr), "true"),
		}
		out.ByCodec = append(out.ByCodec, opt)

		if normEnc != "" && !codecSeen[normEnc] {
			codecSeen[normEnc] = true
			out.Codecs = append(out.Codecs, normEnc)
		}
		if maxFPS > out.MaxFPS {
			out.MaxFPS = maxFPS
		}
		if minFPS > 0 && (out.MinFPS == 0 || minFPS < out.MinFPS) {
			out.MinFPS = minFPS
		}
		if govRange.Min > 0 && (out.GovLength.Min == 0 || govRange.Min < out.GovLength.Min) {
			out.GovLength.Min = govRange.Min
		}
		if govRange.Max > out.GovLength.Max {
			out.GovLength.Max = govRange.Max
		}
		if o.BitrateRange.Min > 0 && (out.Bitrate.Min == 0 || o.BitrateRange.Min < out.Bitrate.Min) {
			out.Bitrate.Min = o.BitrateRange.Min
		}
		if o.BitrateRange.Max > out.Bitrate.Max {
			out.Bitrate.Max = o.BitrateRange.Max
		}
	}
	return out, nil
}

func (c *Client) getVideoEncoderOptionsMedia1(ctx context.Context, cfgToken, profToken string) (VideoEncoderOptions, error) {
	var b strings.Builder
	b.WriteString(`<trt:GetVideoEncoderConfigurationOptions>`)
	if cfgToken != "" {
		fmt.Fprintf(&b, `<trt:ConfigurationToken>%s</trt:ConfigurationToken>`, xmlEscapeText(cfgToken))
	}
	if profToken != "" {
		fmt.Fprintf(&b, `<trt:ProfileToken>%s</trt:ProfileToken>`, xmlEscapeText(profToken))
	}
	b.WriteString(`</trt:GetVideoEncoderConfigurationOptions>`)
	data, err := c.callService(ctx, NSMedia1, b.String(), true, false)
	if err != nil {
		return VideoEncoderOptions{}, err
	}

	type xmlIntRange struct {
		Min int `xml:"Min"`
		Max int `xml:"Max"`
	}
	type xmlRes struct {
		Width  int `xml:"Width"`
		Height int `xml:"Height"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Options struct {
					QualityRange xmlIntRange `xml:"QualityRange"`
					JPEG         *struct {
						Resolutions    []xmlRes    `xml:"ResolutionsAvailable"`
						FrameRateRange xmlIntRange `xml:"FrameRateRange"`
					} `xml:"JPEG"`
					H264 *struct {
						Resolutions    []xmlRes    `xml:"ResolutionsAvailable"`
						GovLengthRange xmlIntRange `xml:"GovLengthRange"`
						FrameRateRange xmlIntRange `xml:"FrameRateRange"`
						Profiles       []string    `xml:"H264ProfilesSupported"`
					} `xml:"H264"`
					Extension *struct {
						H264 *struct {
							BitrateRange xmlIntRange `xml:"BitrateRange"`
						} `xml:"H264"`
					} `xml:"Extension"`
				} `xml:"Options"`
			} `xml:"GetVideoEncoderConfigurationOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return VideoEncoderOptions{}, fmt.Errorf("onvif Media1.GetVideoEncoderConfigurationOptions decode: %w", err)
	}
	opts := env.Body.Resp.Options
	out := VideoEncoderOptions{ConfigToken: cfgToken}
	resSeen := make(map[Resolution]bool)

	addRes := func(in []xmlRes) []Resolution {
		var list []Resolution
		for _, r := range in {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			res := Resolution{Width: r.Width, Height: r.Height}
			list = append(list, res)
			if !resSeen[res] {
				resSeen[res] = true
				out.Resolutions = append(out.Resolutions, res)
			}
		}
		return list
	}

	if opts.H264 != nil {
		var br IntRange
		if opts.Extension != nil && opts.Extension.H264 != nil {
			br = IntRange{Min: opts.Extension.H264.BitrateRange.Min, Max: opts.Extension.H264.BitrateRange.Max}
		}
		co := VideoCodecOption{
			Encoding:       "H.264",
			RawEncoding:    "H264",
			Profiles:       trimStringSlice(opts.H264.Profiles),
			Resolutions:    addRes(opts.H264.Resolutions),
			MinFPS:         opts.H264.FrameRateRange.Min,
			MaxFPS:         opts.H264.FrameRateRange.Max,
			GovLengthRange: IntRange{Min: opts.H264.GovLengthRange.Min, Max: opts.H264.GovLengthRange.Max},
			BitrateRange:   br,
			QualityRange:   IntRange{Min: opts.QualityRange.Min, Max: opts.QualityRange.Max},
		}
		out.ByCodec = append(out.ByCodec, co)
		out.Codecs = append(out.Codecs, "H.264")
		out.MinFPS = co.MinFPS
		out.MaxFPS = co.MaxFPS
		out.GovLength = co.GovLengthRange
		out.Bitrate = br
	}
	if opts.JPEG != nil {
		co := VideoCodecOption{
			Encoding:     "MJPEG",
			RawEncoding:  "JPEG",
			Resolutions:  addRes(opts.JPEG.Resolutions),
			MinFPS:       opts.JPEG.FrameRateRange.Min,
			MaxFPS:       opts.JPEG.FrameRateRange.Max,
			QualityRange: IntRange{Min: opts.QualityRange.Min, Max: opts.QualityRange.Max},
		}
		out.ByCodec = append(out.ByCodec, co)
		out.Codecs = append(out.Codecs, "MJPEG")
		if co.MaxFPS > out.MaxFPS {
			out.MaxFPS = co.MaxFPS
		}
	}
	return out, nil
}

// SetVideoEncoderConfiguration applies partial video encoder updates to
// (ch0, stream) using Media2 first, falling back seamlessly to Media1.
func (c *Client) SetVideoEncoderConfiguration(ctx context.Context, ch0, stream int, upd VideoEncoderUpdate) error {
	_, slot, err := c.ResolveStream(ctx, ch0, stream)
	if err != nil {
		return err
	}
	if slot.VideoEncoderToken == "" {
		return fmt.Errorf("%w: channel %d stream %d has no video encoder token", ErrUnsupported, ch0, stream)
	}

	cur := VideoEncoderConfig{
		Token:               slot.VideoEncoderToken,
		Name:                slot.VideoEncoderName,
		UseCount:            slot.UseCount,
		Encoding:            slot.Encoding,
		RawEncoding:         slot.RawEncoding,
		Profile:             slot.Profile,
		Width:               slot.Width,
		Height:              slot.Height,
		FPS:                 slot.RawFPS,
		BitrateKbps:         slot.BitrateKbps,
		ConstantBitRate:     slot.ConstantBitRate,
		HasCBRAttr:          slot.HasCBRAttr,
		GovLength:           slot.GOP,
		Quality:             slot.Quality,
		SessionTimeout:      slot.SessionTimeout,
		GuaranteedFrameRate: slot.GuaranteedFrameRate,
		FromMedia2:          slot.FromMedia2,
	}
	if cur.FPS <= 0 && slot.FPS > 0 {
		cur.FPS = float64(slot.FPS)
	}
	if cur.Name == "" {
		cur.Name = cur.Token
	}
	if cur.UseCount <= 0 {
		cur.UseCount = 1
	}

	if upd.Encoding != nil && strings.TrimSpace(*upd.Encoding) != "" {
		cur.RawEncoding = DenormalizeVideoCodec(*upd.Encoding)
		cur.Encoding = NormalizeVideoCodec(cur.RawEncoding)
	}
	if upd.Profile != nil && strings.TrimSpace(*upd.Profile) != "" {
		cur.Profile = strings.TrimSpace(*upd.Profile)
	}
	if upd.Width != nil && *upd.Width > 0 {
		cur.Width = *upd.Width
	}
	if upd.Height != nil && *upd.Height > 0 {
		cur.Height = *upd.Height
	}
	if upd.FPS != nil && *upd.FPS > 0 {
		cur.FPS = *upd.FPS
	}
	if upd.BitrateKbps != nil && *upd.BitrateKbps > 0 {
		cur.BitrateKbps = *upd.BitrateKbps
	}
	if upd.ConstantBR != nil {
		cur.ConstantBitRate = *upd.ConstantBR
		cur.HasCBRAttr = true
	}
	if upd.GovLength != nil && *upd.GovLength > 0 {
		cur.GovLength = *upd.GovLength
	}
	if upd.Quality != nil && *upd.Quality > 0 {
		cur.Quality = *upd.Quality
	}

	// Prefer Media2 when device supports it (required for H.265 and CBR).
	if cur.FromMedia2 || c.HasService(ctx, NSMedia2) {
		var attrs strings.Builder
		fmt.Fprintf(&attrs, ` token="%s"`, xmlEscapeText(cur.Token))
		if cur.GovLength > 0 {
			fmt.Fprintf(&attrs, ` GovLength="%d"`, cur.GovLength)
		}
		if cur.Profile != "" {
			fmt.Fprintf(&attrs, ` Profile="%s"`, xmlEscapeText(cur.Profile))
		}
		if cur.GuaranteedFrameRate != "" {
			fmt.Fprintf(&attrs, ` GuaranteedFrameRate="%s"`, xmlEscapeText(cur.GuaranteedFrameRate))
		}
		qualXML := ""
		if cur.Quality > 0 {
			qualXML = fmt.Sprintf(`<tt:Quality>%s</tt:Quality>`, formatFloat(cur.Quality))
		}
		body := fmt.Sprintf(`<tr2:SetVideoEncoderConfiguration><tr2:Configuration%s><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="%t"><tt:FrameRateLimit>%s</tt:FrameRateLimit><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl>%s</tr2:Configuration></tr2:SetVideoEncoderConfiguration>`,
			attrs.String(),
			xmlEscapeText(cur.Name),
			cur.UseCount,
			xmlEscapeText(cur.RawEncoding),
			cur.Width,
			cur.Height,
			cur.ConstantBitRate,
			formatFloat(cur.FPS),
			cur.BitrateKbps,
			qualXML,
		)
		if _, m2Err := c.callService(ctx, NSMedia2, body, true, true); m2Err == nil {
			c.InvalidateTopology()
			return nil
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) || errors.Is(m2Err, ErrAuthorityDenied) || errors.Is(m2Err, ErrInvalidParam) {
			return m2Err
		}
	}

	// Media1 fallback (note: Media1 XSD does not carry H265; H264/JPEG/MPEG4 only).
	sessTimeout := cur.SessionTimeout
	if sessTimeout == "" {
		sessTimeout = "PT60S"
	}
	h264XML := ""
	if strings.EqualFold(cur.RawEncoding, "H264") {
		gov := cur.GovLength
		if gov <= 0 {
			gov = 50
		}
		prof := cur.Profile
		if prof == "" {
			prof = "Main"
		}
		h264XML = fmt.Sprintf(`<tt:H264><tt:GovLength>%d</tt:GovLength><tt:H264Profile>%s</tt:H264Profile></tt:H264>`, gov, xmlEscapeText(prof))
	}
	qual := cur.Quality
	if qual <= 0 {
		qual = 4
	}
	body1 := fmt.Sprintf(`<trt:SetVideoEncoderConfiguration><trt:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:Quality>%s</tt:Quality><tt:RateControl><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl>%s<tt:SessionTimeout>%s</tt:SessionTimeout></trt:Configuration><trt:ForcePersistence>true</trt:ForcePersistence></trt:SetVideoEncoderConfiguration>`,
		xmlEscapeText(cur.Token),
		xmlEscapeText(cur.Name),
		cur.UseCount,
		xmlEscapeText(cur.RawEncoding),
		cur.Width,
		cur.Height,
		formatFloat(qual),
		int(math.Round(cur.FPS)),
		cur.BitrateKbps,
		h264XML,
		xmlEscapeText(sessTimeout),
	)
	if _, err := c.callService(ctx, NSMedia1, body1, true, true); err != nil {
		return err
	}
	c.InvalidateTopology()
	return nil
}

// GetAudioEncoderConfigurationOptions queries Media2 first then Media1.
func (c *Client) GetAudioEncoderConfigurationOptions(ctx context.Context, ch0 int) ([]AudioEncoderOption, error) {
	ch, err := c.ResolveChannel(ctx, ch0)
	if err != nil {
		return nil, err
	}
	cfgTok := ch.AudioEncoderToken
	profTok := ""
	if len(ch.Streams) > 0 {
		profTok = ch.Streams[0].ProfileToken
		if cfgTok == "" {
			cfgTok = ch.Streams[0].AudioEncoderToken
		}
	}

	// Try Media2 first.
	if c.HasService(ctx, NSMedia2) {
		var body string
		if cfgTok != "" {
			body = fmt.Sprintf(`<tr2:GetAudioEncoderConfigurationOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetAudioEncoderConfigurationOptions>`, xmlEscapeText(cfgTok))
		} else if profTok != "" {
			body = fmt.Sprintf(`<tr2:GetAudioEncoderConfigurationOptions><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetAudioEncoderConfigurationOptions>`, xmlEscapeText(profTok))
		} else {
			body = `<tr2:GetAudioEncoderConfigurationOptions/>`
		}
		if data, m2Err := c.callService(ctx, NSMedia2, body, true, false); m2Err == nil {
			if opts, perr := parseAudioEncoderOptionsXML(data); perr == nil && len(opts) > 0 {
				return opts, nil
			}
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
			return nil, m2Err
		}
	}

	// Fallback to Media1.
	var b strings.Builder
	b.WriteString(`<trt:GetAudioEncoderConfigurationOptions>`)
	if cfgTok != "" {
		fmt.Fprintf(&b, `<trt:ConfigurationToken>%s</trt:ConfigurationToken>`, xmlEscapeText(cfgTok))
	}
	if profTok != "" {
		fmt.Fprintf(&b, `<trt:ProfileToken>%s</trt:ProfileToken>`, xmlEscapeText(profTok))
	}
	b.WriteString(`</trt:GetAudioEncoderConfigurationOptions>`)
	data, err := c.callService(ctx, NSMedia1, b.String(), true, false)
	if err != nil {
		return nil, err
	}
	return parseAudioEncoderOptionsXML(data)
}

func parseAudioEncoderOptionsXML(data []byte) ([]AudioEncoderOption, error) {
	var env struct {
		Body struct {
			Resp struct {
				Options []struct {
					Encoding    string `xml:"Encoding"`
					BitrateList struct {
						Items []int `xml:"Items"`
					} `xml:"BitrateList"`
					SampleRateList struct {
						Items []int `xml:"Items"`
					} `xml:"SampleRateList"`
					InnerOptions []struct {
						Encoding    string `xml:"Encoding"`
						BitrateList struct {
							Items []int `xml:"Items"`
						} `xml:"BitrateList"`
						SampleRateList struct {
							Items []int `xml:"Items"`
						} `xml:"SampleRateList"`
					} `xml:"Options"`
				} `xml:"Options"`
			} `xml:"GetAudioEncoderConfigurationOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetAudioEncoderConfigurationOptions decode: %w", err)
	}
	var out []AudioEncoderOption
	for _, o := range env.Body.Resp.Options {
		if raw := strings.TrimSpace(o.Encoding); raw != "" {
			out = append(out, AudioEncoderOption{
				Encoding:    NormalizeAudioCodec(raw),
				RawEncoding: raw,
				Bitrates:    append([]int(nil), o.BitrateList.Items...),
				SampleRates: append([]int(nil), o.SampleRateList.Items...),
			})
		}
		// Media1 wraps <Options><Options><Encoding>...</Encoding></Options></Options>.
		for _, inner := range o.InnerOptions {
			if raw := strings.TrimSpace(inner.Encoding); raw != "" {
				out = append(out, AudioEncoderOption{
					Encoding:    NormalizeAudioCodec(raw),
					RawEncoding: raw,
					Bitrates:    append([]int(nil), inner.BitrateList.Items...),
					SampleRates: append([]int(nil), inner.SampleRateList.Items...),
				})
			}
		}
	}
	return out, nil
}

// GetChannelAudioEncoder returns the AudioEncoderConfig bound to channel ch0.
func (c *Client) GetChannelAudioEncoder(ctx context.Context, ch0 int) (AudioEncoderConfig, error) {
	ch, err := c.ResolveChannel(ctx, ch0)
	if err != nil {
		return AudioEncoderConfig{}, err
	}
	cfgs, err := c.GetAudioEncoderConfigurations(ctx)
	if err != nil {
		return AudioEncoderConfig{}, err
	}
	if ch.AudioEncoderToken != "" {
		for _, cfg := range cfgs {
			if cfg.Token == ch.AudioEncoderToken {
				return cfg, nil
			}
		}
	}
	if ch0 < len(cfgs) {
		return cfgs[ch0], nil
	}
	if len(cfgs) == 1 && ch0 == 0 {
		return cfgs[0], nil
	}
	return AudioEncoderConfig{}, fmt.Errorf("%w: no audio encoder configuration for channel %d", ErrUnsupported, ch0)
}

// SetAudioEncoderConfiguration updates the audio encoder for channel ch0 via
// Media2 first, falling back to Media1.
func (c *Client) SetAudioEncoderConfiguration(ctx context.Context, ch0 int, upd AudioEncoderUpdate) error {
	cur, err := c.GetChannelAudioEncoder(ctx, ch0)
	if err != nil {
		return err
	}
	name := cur.Name
	if name == "" {
		name = cur.Token
	}
	useCount := cur.UseCount
	if useCount <= 0 {
		useCount = 1
	}
	bitrate := cur.Bitrate
	if upd.Bitrate != nil && *upd.Bitrate > 0 {
		bitrate = *upd.Bitrate
	}
	sampleRate := cur.SampleRate
	if upd.SampleRate != nil && *upd.SampleRate > 0 {
		sampleRate = *upd.SampleRate
	}

	if cur.FromMedia2 || c.HasService(ctx, NSMedia2) {
		rawEnc := cur.RawEncoding
		if upd.Encoding != nil && strings.TrimSpace(*upd.Encoding) != "" {
			rawEnc = denormalizeAudioCodec(*upd.Encoding, cur.RawEncoding, true)
		}
		body := fmt.Sprintf(`<tr2:SetAudioEncoderConfiguration><tr2:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Bitrate>%d</tt:Bitrate><tt:SampleRate>%d</tt:SampleRate></tr2:Configuration></tr2:SetAudioEncoderConfiguration>`,
			xmlEscapeText(cur.Token), xmlEscapeText(name), useCount, xmlEscapeText(rawEnc), bitrate, sampleRate)
		if _, m2Err := c.callService(ctx, NSMedia2, body, true, true); m2Err == nil {
			c.InvalidateTopology()
			return nil
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) || errors.Is(m2Err, ErrAuthorityDenied) || errors.Is(m2Err, ErrInvalidParam) {
			return m2Err
		}
	}

	rawEnc1 := cur.RawEncoding
	if upd.Encoding != nil && strings.TrimSpace(*upd.Encoding) != "" {
		rawEnc1 = denormalizeAudioCodec(*upd.Encoding, cur.RawEncoding, false)
	}
	body1 := fmt.Sprintf(`<trt:SetAudioEncoderConfiguration><trt:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Bitrate>%d</tt:Bitrate><tt:SampleRate>%d</tt:SampleRate><tt:SessionTimeout>PT60S</tt:SessionTimeout></trt:Configuration><trt:ForcePersistence>true</trt:ForcePersistence></trt:SetAudioEncoderConfiguration>`,
		xmlEscapeText(cur.Token), xmlEscapeText(name), useCount, xmlEscapeText(rawEnc1), bitrate, sampleRate)
	if _, err := c.callService(ctx, NSMedia1, body1, true, true); err != nil {
		return err
	}
	c.InvalidateTopology()
	return nil
}

// GetStreamUri returns the sanitized live RTSP URI for (ch0, stream) without
// embedded credentials (host rewritten to c.host, discovered port preserved
// unless overridden by SetRTSPPort).
func (c *Client) GetStreamUri(ctx context.Context, ch0, stream int) (string, error) {
	_, slot, err := c.ResolveStream(ctx, ch0, stream)
	if err != nil {
		return "", err
	}
	cacheKey := fmt.Sprintf("%d:%d", ch0, stream)
	c.mu.Lock()
	if c.rtspLiveCache != nil {
		if u, ok := c.rtspLiveCache[cacheKey]; ok && u != "" {
			c.mu.Unlock()
			return u, nil
		}
	}
	c.mu.Unlock()

	var rawURI string
	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:GetStreamUri><tr2:Protocol>RTSP</tr2:Protocol><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetStreamUri>`,
			xmlEscapeText(slot.ProfileToken))
		if data, m2Err := c.callService(ctx, NSMedia2, body, true, false); m2Err == nil {
			var env struct {
				Body struct {
					Resp struct {
						Uri string `xml:"Uri"`
					} `xml:"GetStreamUriResponse"`
				} `xml:"Body"`
			}
			if xml.Unmarshal(data, &env) == nil {
				rawURI = strings.TrimSpace(env.Body.Resp.Uri)
			}
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
			return "", m2Err
		}
	}
	if rawURI == "" {
		body := fmt.Sprintf(`<trt:GetStreamUri><trt:StreamSetup><tt:Stream>RTP-Unicast</tt:Stream><tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport></trt:StreamSetup><trt:ProfileToken>%s</trt:ProfileToken></trt:GetStreamUri>`,
			xmlEscapeText(slot.ProfileToken))
		data, err := c.callService(ctx, NSMedia1, body, true, false)
		if err != nil {
			return "", err
		}
		var env struct {
			Body struct {
				Resp struct {
					MediaUri struct {
						Uri string `xml:"Uri"`
					} `xml:"MediaUri"`
				} `xml:"GetStreamUriResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return "", fmt.Errorf("onvif GetStreamUri decode: %w", err)
		}
		rawURI = strings.TrimSpace(env.Body.Resp.MediaUri.Uri)
	}
	if rawURI == "" {
		return "", fmt.Errorf("onvif GetStreamUri returned empty URI for ch=%d stream=%d", ch0, stream)
	}

	sanitized := c.rewriteRTSPURI(rawURI, false)
	c.mu.Lock()
	if c.rtspLiveCache == nil {
		c.rtspLiveCache = make(map[string]string)
	}
	c.rtspLiveCache[cacheKey] = sanitized
	c.mu.Unlock()
	return sanitized, nil
}

// GetAuthenticatedStreamUri returns the live RTSP URI with client credentials
// embedded for ffmpeg / Shinobi consumption.
func (c *Client) GetAuthenticatedStreamUri(ctx context.Context, ch0, stream int) (string, error) {
	u, err := c.GetStreamUri(ctx, ch0, stream)
	if err != nil {
		return "", err
	}
	return c.rewriteRTSPURI(u, true), nil
}

// GetSnapshotUri fetches and sanitizes the HTTP snapshot URI for (ch0, stream).
func (c *Client) GetSnapshotUri(ctx context.Context, ch0, stream int) (string, error) {
	_, slot, err := c.ResolveStream(ctx, ch0, stream)
	if err != nil {
		return "", err
	}
	var rawURI string
	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:GetSnapshotUri><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetSnapshotUri>`,
			xmlEscapeText(slot.ProfileToken))
		if data, m2Err := c.callService(ctx, NSMedia2, body, true, false); m2Err == nil {
			var env struct {
				Body struct {
					Resp struct {
						Uri string `xml:"Uri"`
					} `xml:"GetSnapshotUriResponse"`
				} `xml:"Body"`
			}
			if xml.Unmarshal(data, &env) == nil {
				rawURI = strings.TrimSpace(env.Body.Resp.Uri)
			}
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
			return "", m2Err
		}
	}
	if rawURI == "" {
		body := fmt.Sprintf(`<trt:GetSnapshotUri><trt:ProfileToken>%s</trt:ProfileToken></trt:GetSnapshotUri>`,
			xmlEscapeText(slot.ProfileToken))
		data, err := c.callService(ctx, NSMedia1, body, true, false)
		if err != nil {
			return "", err
		}
		var env struct {
			Body struct {
				Resp struct {
					MediaUri struct {
						Uri string `xml:"Uri"`
					} `xml:"MediaUri"`
				} `xml:"GetSnapshotUriResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return "", fmt.Errorf("onvif GetSnapshotUri decode: %w", err)
		}
		rawURI = strings.TrimSpace(env.Body.Resp.MediaUri.Uri)
	}
	if rawURI == "" {
		return "", fmt.Errorf("%w: GetSnapshotUri returned empty URI", ErrUnsupported)
	}
	return c.rewriteXAddr(rawURI), nil
}

// Snapshot fetches a live JPEG frame for (ch0, stream) via GetSnapshotUri
// (transparently negotiating unauth, RFC 2617/7616 HTTP Digest, and HTTP Basic
// across firmwares), falling back to a single-frame RTSP capture via ffmpeg if
// SnapshotUri is unavailable or returns non-JPEG bytes.
func (c *Client) Snapshot(ctx context.Context, ch0, stream int) ([]byte, error) {
	var firstErr error
	if snapURL, err := c.GetSnapshotUri(ctx, ch0, stream); err == nil && snapURL != "" {
		img, status, herr := c.httpGetDigestBasic(ctx, snapURL)
		if herr == nil && isValidJPEG(img) {
			return img, nil
		}
		if herr != nil {
			if errors.Is(herr, ErrAuthFailed) || errors.Is(herr, ErrAccountLocked) {
				return nil, herr
			}
			firstErr = herr
		} else {
			firstErr = fmt.Errorf("onvif snapshot HTTP %d returned invalid JPEG (%d bytes)", status, len(img))
		}
	} else if err != nil {
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrInvalidParam) {
			return nil, err
		}
		firstErr = err
	}

	// Fallback: RTSP single-frame grab via ffmpeg.
	jpg, rtspErr := c.snapshotRTSP(ctx, ch0, stream)
	if rtspErr == nil {
		return jpg, nil
	}
	if firstErr != nil {
		return nil, fmt.Errorf("onvif snapshot ch=%d stream=%d: http=%v; rtsp=%v", ch0, stream, firstErr, rtspErr)
	}
	return nil, rtspErr
}

func (c *Client) snapshotRTSP(ctx context.Context, ch0, stream int) ([]byte, error) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg not found: %w", err)
	}
	rtspURL, err := c.GetAuthenticatedStreamUri(ctx, ch0, stream)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(sctx, ffmpegBin,
		"-nostdin", "-loglevel", "error",
		"-rtsp_transport", "tcp",
		"-i", rtspURL,
		"-frames:v", "1",
		"-f", "image2",
		"-c:v", "mjpeg",
		"-q:v", "4",
		"pipe:1",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("onvif RTSP snapshot ch=%d: %w", ch0, err)
	}
	if !isValidJPEG(out) {
		return nil, fmt.Errorf("onvif RTSP snapshot ch=%d returned invalid JPEG (%d bytes)", ch0, len(out))
	}
	return out, nil
}

// --- OSD (Media2 first, Media1 fallback, supporting CreateOSD when PlainText is absent) ---

// IsPlainTextOSD reports whether osd is a plain-text label overlay.
func IsPlainTextOSD(osd OSD) bool {
	if strings.EqualFold(osd.TextType, "Plain") {
		return true
	}
	return osd.TextType == "" && strings.TrimSpace(osd.PlainText) != ""
}

// IsDateTimeOSD reports whether osd is a date/time overlay.
func IsDateTimeOSD(osd OSD) bool {
	switch strings.ToLower(strings.TrimSpace(osd.TextType)) {
	case "dateandtime", "date", "time":
		return true
	default:
		return osd.DateFormat != "" || osd.TimeFormat != ""
	}
}

// GetOSDs returns all OSD entries on the device (or filtered by configToken if non-empty).
func (c *Client) GetOSDs(ctx context.Context, configToken string) ([]OSD, error) {
	if c.HasService(ctx, NSMedia2) {
		body := `<tr2:GetOSDs/>`
		if configToken != "" {
			body = fmt.Sprintf(`<tr2:GetOSDs><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetOSDs>`, xmlEscapeText(configToken))
		}
		if data, err := c.callService(ctx, NSMedia2, body, true, false); err == nil {
			return parseGetOSDsXML(data)
		} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
			return nil, err
		}
	}
	body1 := `<trt:GetOSDs/>`
	if configToken != "" {
		body1 = fmt.Sprintf(`<trt:GetOSDs><trt:ConfigurationToken>%s</trt:ConfigurationToken></trt:GetOSDs>`, xmlEscapeText(configToken))
	}
	data, err := c.callService(ctx, NSMedia1, body1, true, false)
	if err != nil {
		return nil, err
	}
	return parseGetOSDsXML(data)
}

func parseGetOSDsXML(data []byte) ([]OSD, error) {
	var env struct {
		Body struct {
			Resp struct {
				OSDs []struct {
					Token            string `xml:"token,attr"`
					VideoSourceToken string `xml:"VideoSourceConfigurationToken"`
					Type             string `xml:"Type"`
					Position         struct {
						Type string `xml:"Type"`
						Pos  struct {
							X float64 `xml:"x,attr"`
							Y float64 `xml:"y,attr"`
						} `xml:"Pos"`
					} `xml:"Position"`
					TextString struct {
						Type       string `xml:"Type"`
						DateFormat string `xml:"DateFormat"`
						TimeFormat string `xml:"TimeFormat"`
						FontSize   int    `xml:"FontSize"`
						PlainText  string `xml:"PlainText"`
					} `xml:"TextString"`
				} `xml:"OSDs"`
			} `xml:"GetOSDsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetOSDs decode: %w", err)
	}
	out := make([]OSD, 0, len(env.Body.Resp.OSDs))
	for _, raw := range env.Body.Resp.OSDs {
		out = append(out, OSD{
			Token:            strings.TrimSpace(raw.Token),
			VideoSourceToken: strings.TrimSpace(raw.VideoSourceToken),
			Type:             strings.TrimSpace(raw.Type),
			TextType:         strings.TrimSpace(raw.TextString.Type),
			PlainText:        strings.TrimSpace(raw.TextString.PlainText),
			DateFormat:       strings.TrimSpace(raw.TextString.DateFormat),
			TimeFormat:       strings.TrimSpace(raw.TextString.TimeFormat),
			FontSize:         raw.TextString.FontSize,
			PositionType:     strings.TrimSpace(raw.Position.Type),
			PosX:             raw.Position.Pos.X,
			PosY:             raw.Position.Pos.Y,
		})
	}
	return out, nil
}

// GetChannelOSDs returns all OSD entries belonging to 0-based channel ch0,
// cleanly handling non-numeric tokens on single-channel IPCs (e.g. HeroSpeed
// VideoStream_Config_Token / OsdToken) as well as multi-channel NVRs.
func (c *Client) GetChannelOSDs(ctx context.Context, ch0 int) ([]OSD, error) {
	topo, err := c.DiscoverTopology(ctx)
	if err != nil {
		return nil, err
	}
	if ch0 < 0 || ch0 >= len(topo) {
		return nil, fmt.Errorf("%w: channel %d out of range", ErrInvalidParam, ch0)
	}
	ch := topo[ch0]
	// Fetch filtered first; if empty and single-channel, retry unfiltered.
	all, err := c.GetOSDs(ctx, ch.VideoSourceConfigToken)
	if err != nil && ch.VideoSourceConfigToken != "" {
		all, err = c.GetOSDs(ctx, "")
	}
	if err != nil {
		return nil, err
	}
	if len(topo) == 1 {
		return all, nil
	}
	var out []OSD
	for _, o := range all {
		if o.VideoSourceToken == "" ||
			o.VideoSourceToken == ch.VideoSourceConfigToken ||
			o.VideoSourceToken == ch.VideoSourceToken {
			out = append(out, o)
		}
	}
	return out, nil
}

// GetOSDOptions queries Media2.GetOSDOptions first (which returns populated
// MaximumNumberOfOSDs & FontSizeRange on firmwares where Media1 returns empty),
// falling back to Media1.
func (c *Client) GetOSDOptions(ctx context.Context, ch0 int) (OSDOptions, error) {
	ch, err := c.ResolveChannel(ctx, ch0)
	if err != nil {
		return OSDOptions{}, err
	}
	cfgTok := ch.VideoSourceConfigToken
	if cfgTok == "" {
		cfgTok = ch.VideoSourceToken
	}

	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:GetOSDOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetOSDOptions>`, xmlEscapeText(cfgTok))
		if data, m2Err := c.callService(ctx, NSMedia2, body, true, false); m2Err == nil {
			if opts, perr := parseOSDOptionsXML(data); perr == nil && (opts.MaxTotal > 0 || opts.MaxPlainText > 0 || len(opts.TextTypes) > 0) {
				return opts, nil
			}
		} else if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) {
			return OSDOptions{}, m2Err
		}
	}

	body1 := fmt.Sprintf(`<trt:GetOSDOptions><trt:ConfigurationToken>%s</trt:ConfigurationToken></trt:GetOSDOptions>`, xmlEscapeText(cfgTok))
	data, err := c.callService(ctx, NSMedia1, body1, true, false)
	if err != nil {
		return OSDOptions{}, err
	}
	return parseOSDOptionsXML(data)
}

func parseOSDOptionsXML(data []byte) (OSDOptions, error) {
	var env struct {
		Body struct {
			Resp struct {
				Opts struct {
					Max struct {
						Total       int `xml:"Total,attr"`
						PlainText   int `xml:"PlainText,attr"`
						DateAndTime int `xml:"DateAndTime,attr"`
					} `xml:"MaximumNumberOfOSDs"`
					PositionOption []string `xml:"PositionOption"`
					TextOption     struct {
						Type          []string `xml:"Type"`
						DateFormat    []string `xml:"DateFormat"`
						TimeFormat    []string `xml:"TimeFormat"`
						FontSizeRange struct {
							Min int `xml:"Min"`
							Max int `xml:"Max"`
						} `xml:"FontSizeRange"`
					} `xml:"TextOption"`
				} `xml:"OSDOptions"`
			} `xml:"GetOSDOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return OSDOptions{}, fmt.Errorf("onvif GetOSDOptions decode: %w", err)
	}
	o := env.Body.Resp.Opts
	return OSDOptions{
		MaxTotal:        o.Max.Total,
		MaxPlainText:    o.Max.PlainText,
		MaxDateAndTime:  o.Max.DateAndTime,
		PositionOptions: trimStringSlice(o.PositionOption),
		TextTypes:       trimStringSlice(o.TextOption.Type),
		DateFormats:     trimStringSlice(o.TextOption.DateFormat),
		TimeFormats:     trimStringSlice(o.TextOption.TimeFormat),
		FontSizeRange:   IntRange{Min: o.TextOption.FontSizeRange.Min, Max: o.TextOption.FontSizeRange.Max},
	}, nil
}

func buildOSDInnerXML(osd OSD) string {
	osdType := osd.Type
	if osdType == "" {
		osdType = "Text"
	}
	posType := osd.PositionType
	if posType == "" {
		posType = "Custom"
	}
	posXML := fmt.Sprintf(`<tt:Type>%s</tt:Type>`, xmlEscapeText(posType))
	if strings.EqualFold(posType, "Custom") {
		posXML += fmt.Sprintf(`<tt:Pos x="%s" y="%s"/>`, formatFloat(osd.PosX), formatFloat(osd.PosY))
	}
	textType := osd.TextType
	if textType == "" {
		if osd.DateFormat != "" || osd.TimeFormat != "" {
			textType = "DateAndTime"
		} else {
			textType = "Plain"
		}
	}
	var ts strings.Builder
	fmt.Fprintf(&ts, `<tt:Type>%s</tt:Type>`, xmlEscapeText(textType))
	if IsDateTimeOSD(osd) {
		if osd.DateFormat != "" {
			fmt.Fprintf(&ts, `<tt:DateFormat>%s</tt:DateFormat>`, xmlEscapeText(osd.DateFormat))
		}
		if osd.TimeFormat != "" {
			fmt.Fprintf(&ts, `<tt:TimeFormat>%s</tt:TimeFormat>`, xmlEscapeText(osd.TimeFormat))
		}
	}
	if osd.FontSize > 0 {
		fmt.Fprintf(&ts, `<tt:FontSize>%d</tt:FontSize>`, osd.FontSize)
	}
	if strings.EqualFold(textType, "Plain") {
		fmt.Fprintf(&ts, `<tt:PlainText>%s</tt:PlainText>`, xmlEscapeText(osd.PlainText))
	}
	return fmt.Sprintf(`<tt:VideoSourceConfigurationToken>%s</tt:VideoSourceConfigurationToken><tt:Type>%s</tt:Type><tt:Position>%s</tt:Position><tt:TextString>%s</tt:TextString>`,
		xmlEscapeText(osd.VideoSourceToken),
		xmlEscapeText(osdType),
		posXML,
		ts.String(),
	)
}

// SetOSD updates an existing OSD entry (Media2 first, Media1 fallback).
func (c *Client) SetOSD(ctx context.Context, osd OSD) error {
	if strings.TrimSpace(osd.Token) == "" {
		return fmt.Errorf("%w: SetOSD requires non-empty OSD token", ErrInvalidParam)
	}
	inner := buildOSDInnerXML(osd)
	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:SetOSD><tr2:OSD token="%s">%s</tr2:OSD></tr2:SetOSD>`, xmlEscapeText(osd.Token), inner)
		if _, err := c.callService(ctx, NSMedia2, body, true, true); err == nil {
			return nil
		} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) || errors.Is(err, ErrInvalidParam) {
			return err
		}
	}
	body1 := fmt.Sprintf(`<trt:SetOSD><trt:OSD token="%s">%s</trt:OSD></trt:SetOSD>`, xmlEscapeText(osd.Token), inner)
	_, err := c.callService(ctx, NSMedia1, body1, true, true)
	return err
}

// CreateOSD creates a new OSD entry and returns its assigned OSDToken.
// Essential on cameras like HeroSpeed where GetOSDs initially returns only a
// DateAndTime OSD and zero PlainText OSDs.
func (c *Client) CreateOSD(ctx context.Context, osd OSD) (string, error) {
	inner := buildOSDInnerXML(osd)
	tokAttr := ""
	if strings.TrimSpace(osd.Token) != "" {
		tokAttr = fmt.Sprintf(` token="%s"`, xmlEscapeText(osd.Token))
	}
	parseResp := func(data []byte) string {
		var env struct {
			Body struct {
				Resp struct {
					OSDToken string `xml:"OSDToken"`
				} `xml:"CreateOSDResponse"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal(data, &env)
		return strings.TrimSpace(env.Body.Resp.OSDToken)
	}
	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:CreateOSD><tr2:OSD%s>%s</tr2:OSD></tr2:CreateOSD>`, tokAttr, inner)
		if data, err := c.callService(ctx, NSMedia2, body, true, true); err == nil {
			return parseResp(data), nil
		} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) || errors.Is(err, ErrInvalidParam) {
			return "", err
		}
	}
	body1 := fmt.Sprintf(`<trt:CreateOSD><trt:OSD%s>%s</trt:OSD></trt:CreateOSD>`, tokAttr, inner)
	data, err := c.callService(ctx, NSMedia1, body1, true, true)
	if err != nil {
		return "", err
	}
	return parseResp(data), nil
}

// DeleteOSD removes an OSD entry by token (Media2 first, Media1 fallback).
func (c *Client) DeleteOSD(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: DeleteOSD requires non-empty token", ErrInvalidParam)
	}
	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:DeleteOSD><tr2:OSDToken>%s</tr2:OSDToken></tr2:DeleteOSD>`, xmlEscapeText(token))
		if _, err := c.callService(ctx, NSMedia2, body, true, true); err == nil {
			return nil
		} else if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
			return err
		}
	}
	body1 := fmt.Sprintf(`<trt:DeleteOSD><trt:OSDToken>%s</trt:OSDToken></trt:DeleteOSD>`, xmlEscapeText(token))
	_, err := c.callService(ctx, NSMedia1, body1, true, true)
	return err
}

// --- Media2 Privacy Masks (GetMasks / CreateMask / ModifyMask / DeleteMask) ---

func (c *Client) checkMaskCapability(ctx context.Context) error {
	caps := c.Media2Caps(ctx)
	if !caps.Supported {
		return fmt.Errorf("%w: Media2 privacy mask service not advertised", ErrUnsupported)
	}
	if caps.MaskKnown && !caps.Mask {
		return fmt.Errorf("%w: device Media2 capabilities report Mask=false", ErrUnsupported)
	}
	return nil
}

// GetMaskOptions queries Media2 tr2:GetMaskOptions for channel ch0 to obtain
// MaxMasks, supported mask rendering Types (Color/Pixelated/Mosaic/Blurred),
// and polygon constraints.
func (c *Client) GetMaskOptions(ctx context.Context, ch0 int) (MaskOptions, error) {
	if err := c.checkMaskCapability(ctx); err != nil {
		return MaskOptions{}, err
	}
	cfgTok := ""
	if ch0 >= 0 {
		ch, err := c.ResolveChannel(ctx, ch0)
		if err != nil {
			return MaskOptions{}, err
		}
		cfgTok = strings.TrimSpace(ch.VideoSourceConfigToken)
		if cfgTok == "" {
			cfgTok = strings.TrimSpace(ch.VideoSourceToken)
		}
	}
	body := `<tr2:GetMaskOptions/>`
	if cfgTok != "" {
		body = fmt.Sprintf(`<tr2:GetMaskOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetMaskOptions>`, xmlEscapeText(cfgTok))
	}
	data, err := c.callService(ctx, NSMedia2, body, true, false)
	if err != nil {
		return MaskOptions{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Options struct {
					MaxMasks        int      `xml:"MaxMasks,attr"`
					MaxPoints       int      `xml:"MaxPoints,attr"`
					RectangleOnly   string   `xml:"RectangleOnly,attr"`
					SingleColorOnly string   `xml:"SingleColorOnly,attr"`
					MaxMasksElem    int      `xml:"MaxMasks"`
					MaxPointsElem   int      `xml:"MaxPoints"`
					Types           []string `xml:"Types"`
					Type            []string `xml:"Type"`
				} `xml:"Options"`
			} `xml:"GetMaskOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return MaskOptions{}, fmt.Errorf("onvif GetMaskOptions decode: %w", err)
	}
	opt := env.Body.Resp.Options
	maxMasks := opt.MaxMasks
	if maxMasks <= 0 {
		maxMasks = opt.MaxMasksElem
	}
	maxPoints := opt.MaxPoints
	if maxPoints <= 0 {
		maxPoints = opt.MaxPointsElem
	}
	seen := make(map[string]bool)
	var types []string
	for _, raw := range append(opt.Types, opt.Type...) {
		t := strings.TrimSpace(raw)
		if t != "" && !seen[t] {
			seen[t] = true
			types = append(types, t)
		}
	}
	return MaskOptions{
		MaxMasks:        maxMasks,
		MaxPoints:       maxPoints,
		Types:           types,
		RectangleOnly:   strings.EqualFold(strings.TrimSpace(opt.RectangleOnly), "true") || strings.TrimSpace(opt.RectangleOnly) == "1",
		SingleColorOnly: strings.EqualFold(strings.TrimSpace(opt.SingleColorOnly), "true") || strings.TrimSpace(opt.SingleColorOnly) == "1",
	}, nil
}

// GetMasks lists Media2 privacy masks for channel ch0 (or all if ch0 < 0).
func (c *Client) GetMasks(ctx context.Context, ch0 int) ([]Mask, error) {
	if err := c.checkMaskCapability(ctx); err != nil {
		return nil, err
	}
	cfgTok := ""
	vsTok := ""
	if ch0 >= 0 {
		ch, err := c.ResolveChannel(ctx, ch0)
		if err != nil {
			return nil, err
		}
		cfgTok = strings.TrimSpace(ch.VideoSourceConfigToken)
		vsTok = strings.TrimSpace(ch.VideoSourceToken)
		if cfgTok == "" {
			cfgTok = vsTok
		}
	}
	body := `<tr2:GetMasks/>`
	if cfgTok != "" {
		body = fmt.Sprintf(`<tr2:GetMasks><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetMasks>`, xmlEscapeText(cfgTok))
	}
	data, err := c.callService(ctx, NSMedia2, body, true, false)
	if err != nil {
		return nil, err
	}
	type rawMask struct {
		Token              string `xml:"token,attr"`
		ConfigurationToken string `xml:"ConfigurationToken"`
		Polygon            struct {
			Points []struct {
				X float64 `xml:"x,attr"`
				Y float64 `xml:"y,attr"`
			} `xml:"Point"`
		} `xml:"Polygon"`
		Type    string `xml:"Type"`
		Enabled bool   `xml:"Enabled"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Masks []rawMask `xml:"Masks"`
				Mask  []rawMask `xml:"Mask"`
			} `xml:"GetMasksResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetMasks decode: %w", err)
	}
	rawList := env.Body.Resp.Masks
	if len(rawList) == 0 && len(env.Body.Resp.Mask) > 0 {
		rawList = env.Body.Resp.Mask
	}
	out := make([]Mask, 0, len(rawList))
	for _, m := range rawList {
		mCfgTok := strings.TrimSpace(m.ConfigurationToken)
		// Guard against NVRs that ignore the ConfigurationToken request filter and
		// return masks across all channels.
		if ch0 >= 0 && cfgTok != "" && mCfgTok != "" && mCfgTok != cfgTok && (vsTok == "" || mCfgTok != vsTok) {
			continue
		}
		pts := make([]Point, 0, len(m.Polygon.Points))
		for _, pt := range m.Polygon.Points {
			pts = append(pts, Point{X: pt.X, Y: pt.Y})
		}
		out = append(out, Mask{
			Token:              strings.TrimSpace(m.Token),
			ConfigurationToken: mCfgTok,
			Polygon:            pts,
			Type:               strings.TrimSpace(m.Type),
			Enabled:            m.Enabled,
		})
	}
	return out, nil
}

func buildMaskXML(m Mask) string {
	mType := strings.TrimSpace(m.Type)
	if mType == "" {
		mType = "Color"
	}
	var pts strings.Builder
	for _, p := range m.Polygon {
		fmt.Fprintf(&pts, `<tt:Point x="%s" y="%s"/>`, formatFloat(clampFloat(p.X, -1, 1)), formatFloat(clampFloat(p.Y, -1, 1)))
	}
	return fmt.Sprintf(`<tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>%s</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled>`,
		xmlEscapeText(m.ConfigurationToken), pts.String(), xmlEscapeText(mType), m.Enabled)
}

// CreateMask creates a Media2 privacy mask and returns its assigned Token.
func (c *Client) CreateMask(ctx context.Context, m Mask) (string, error) {
	if err := c.checkMaskCapability(ctx); err != nil {
		return "", err
	}
	if len(m.Polygon) < 3 {
		return "", fmt.Errorf("%w: privacy mask polygon requires at least 3 points", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:CreateMask><tr2:Mask>%s</tr2:Mask></tr2:CreateMask>`, buildMaskXML(m))
	data, err := c.callService(ctx, NSMedia2, body, true, true)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Token string `xml:"Token"`
			} `xml:"CreateMaskResponse"`
		} `xml:"Body"`
	}
	_ = xml.Unmarshal(data, &env)
	return strings.TrimSpace(env.Body.Resp.Token), nil
}

// ModifyMask updates an existing Media2 privacy mask.
func (c *Client) ModifyMask(ctx context.Context, m Mask) error {
	if err := c.checkMaskCapability(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(m.Token) == "" {
		return fmt.Errorf("%w: ModifyMask requires non-empty token", ErrInvalidParam)
	}
	if len(m.Polygon) < 3 {
		return fmt.Errorf("%w: privacy mask polygon requires at least 3 points", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:ModifyMask><tr2:Mask token="%s">%s</tr2:Mask></tr2:ModifyMask>`,
		xmlEscapeText(m.Token), buildMaskXML(m))
	_, err := c.callService(ctx, NSMedia2, body, true, true)
	return err
}

// DeleteMask removes a Media2 privacy mask by token.
func (c *Client) DeleteMask(ctx context.Context, token string) error {
	if err := c.checkMaskCapability(ctx); err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("%w: DeleteMask requires non-empty token", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:DeleteMask><tr2:Token>%s</tr2:Token></tr2:DeleteMask>`, xmlEscapeText(token))
	_, err := c.callService(ctx, NSMedia2, body, true, true)
	return err
}

func normalizeSyncPointError(err error) error {
	if err == nil || errors.Is(err, ErrUnsupported) {
		return err
	}
	var se *SOAPError
	if errors.As(err, &se) {
		combined := strings.ToLower(se.Subcode + " " + se.Reason + " " + se.Body)
		if strings.Contains(combined, "methodnotsupported") ||
			strings.Contains(combined, "method not supported") ||
			strings.Contains(combined, "actionnotsupported") ||
			strings.Contains(combined, "action not supported") ||
			strings.Contains(combined, "optionalactionnotimplemented") ||
			strings.Contains(combined, "notimplemented") ||
			strings.Contains(combined, "not supported") ||
			strings.Contains(combined, "unsupported") {
			return fmt.Errorf("%w: %w", ErrUnsupported, err)
		}
	}
	return err
}

// SetSynchronizationPoint requests an immediate intra-frame (IDR keyframe) on
// the active stream for 0-based channel ch0 and stream index (0=main, 1=sub...).
// It resolves the profile token via cached topology (GetProfiles), tries ONVIF
// Media2 (tr2:SetSynchronizationPoint) first when available, and falls back to
// ONVIF Media1 (trt:SetSynchronizationPoint). SOAP ActionNotSupported and
// MethodNotSupported faults are mapped cleanly to ErrUnsupported.
func (c *Client) SetSynchronizationPoint(ctx context.Context, ch0, stream int) error {
	if c == nil {
		return fmt.Errorf("%w: nil client", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	_, slot, err := c.ResolveStream(ctx, ch0, stream)
	if err != nil {
		return err
	}
	profToken := strings.TrimSpace(slot.ProfileToken)
	if profToken == "" {
		return fmt.Errorf("%w: channel %d stream %d has no profile token", ErrUnsupported, ch0, stream)
	}

	if c.HasService(ctx, NSMedia2) {
		body := fmt.Sprintf(`<tr2:SetSynchronizationPoint><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:SetSynchronizationPoint>`,
			xmlEscapeText(profToken))
		_, m2Err := c.callService(ctx, NSMedia2, body, true, false)
		if m2Err == nil {
			return nil
		}
		m2Err = normalizeSyncPointError(m2Err)
		if errors.Is(m2Err, ErrAuthFailed) || errors.Is(m2Err, ErrAccountLocked) || errors.Is(m2Err, ErrAuthorityDenied) {
			return m2Err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	body1 := fmt.Sprintf(`<trt:SetSynchronizationPoint><trt:ProfileToken>%s</trt:ProfileToken></trt:SetSynchronizationPoint>`,
		xmlEscapeText(profToken))
	if _, err := c.callService(ctx, NSMedia1, body1, true, false); err != nil {
		return normalizeSyncPointError(err)
	}
	return nil
}
