package seetong

import (
	"context"
	"fmt"
	"strings"
)

// Native Seetong PTZ_CMD command tokens.
var validPTZCommands = map[string]string{
	// Native Seetong commands
	"up":          "up",
	"down":        "down",
	"left":        "left",
	"right":       "right",
	"left_up":     "left_up",
	"left_down":   "left_down",
	"right_up":    "right_up",
	"right_down":  "right_down",
	"zoomtele":    "zoomtele",
	"zoomwide":    "zoomwide",
	"callpreset":  "callpreset",
	"setpreset":   "setpreset",
	"clearpreset": "clearpreset",
	"stop":        "stop",

	// Friendly kspcam / Dahua PTZ code aliases (lowercased)
	"leftup":     "left_up",
	"leftdown":   "left_down",
	"rightup":    "right_up",
	"rightdown":  "right_down",
	"gotopreset": "callpreset",
}

// NormalizePTZCmd maps either native Seetong commands ("up", "left_up",
// "zoomtele", "callpreset", "stop") or kspcam aliases ("LeftUp", "GotoPreset")
// into the exact Seetong <cmd> token.
func NormalizePTZCmd(cmd string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(cmd))
	norm, ok := validPTZCommands[key]
	if !ok {
		return "", fmt.Errorf("%w: unsupported PTZ command %q", ErrInvalidParam, cmd)
	}
	return norm, nil
}

// PTZMove sends a PTZ_CONTROL_MESSAGE / PTZ_CMD frame:
//
//	<xml><cmd>...</cmd><panspeed>N</panspeed><tiltspeed>N</tiltspeed></xml>
//
// For continuous pan/tilt/zoom commands, panSpeed and tiltSpeed are clamped into
// [1, 8] (defaulting to 4 when <= 0). For "stop", both speeds are sent as 0.
// For preset commands ("callpreset", "setpreset", "clearpreset"), panSpeed
// carries the 1-based preset index (1..255).
func (c *Client) PTZMove(ctx context.Context, cmd string, panSpeed, tiltSpeed int) error {
	norm, err := NormalizePTZCmd(cmd)
	if err != nil {
		return err
	}

	switch norm {
	case "stop":
		panSpeed = 0
		tiltSpeed = 0
	case "callpreset", "setpreset", "clearpreset":
		if panSpeed < 1 || panSpeed > 255 {
			return fmt.Errorf("%w: PTZ preset index must be in 1..255, got %d", ErrInvalidParam, panSpeed)
		}
		tiltSpeed = 0
	default:
		if panSpeed <= 0 {
			panSpeed = 4
		}
		if panSpeed > 8 {
			panSpeed = 8
		}
		if tiltSpeed <= 0 {
			tiltSpeed = panSpeed
		}
		if tiltSpeed > 8 {
			tiltSpeed = 8
		}
	}

	body := fmt.Sprintf("<xml><cmd>%s</cmd><panspeed>%d</panspeed><tiltspeed>%d</tiltspeed></xml>",
		EscapeXMLAttr(norm), panSpeed, tiltSpeed)
	_, err = c.doOK(ctx, MsgTypePTZ, CodePTZCmd, 0, body)
	return err
}
