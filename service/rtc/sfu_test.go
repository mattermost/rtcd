// Copyright (c) 2022-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package rtc

import (
	"testing"

	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/require"
)

func TestShouldSkipTrack(t *testing.T) {
	vp8, av1 := webrtc.MimeTypeVP8, webrtc.MimeTypeAV1
	tcs := []struct {
		name                string
		isScreen            bool
		mimeType            string
		senderAV1           bool
		receiverAV1         bool
		hasOtherCameraCodec bool
		skip                bool
	}{
		// Camera, VP8-only sender.
		{"VP8 camera, both AV1 capable (MM-70762)", false, vp8, true, true, false, false},
		{"VP8 camera, receiver without AV1", false, vp8, true, false, false, false},
		{"VP8 camera, sender without AV1", false, vp8, false, true, false, false},
		// Camera, dual-codec sender, AV1 track installed first (MM-73329).
		{"AV1 camera first, receiver with AV1", false, av1, true, true, false, false},
		{"AV1 camera first, receiver without AV1", false, av1, true, false, false, true},
		{"VP8 camera after AV1, receiver with AV1", false, vp8, true, true, true, true},
		{"VP8 camera after AV1, receiver without AV1", false, vp8, true, false, true, false},
		// Camera, dual-codec sender, VP8 track installed first (MM-73329).
		{"AV1 camera after VP8, receiver with AV1", false, av1, true, true, true, true},
		{"AV1 camera after VP8, receiver without AV1", false, av1, true, false, true, true},
		// Screen.
		{"VP8 screen, both AV1 capable", true, vp8, true, true, false, true},
		{"VP8 screen, receiver without AV1", true, vp8, true, false, false, false},
		{"VP8 screen, sender without AV1", true, vp8, false, true, false, false},
		{"AV1 screen, receiver with AV1", true, av1, true, true, false, false},
		{"AV1 screen, receiver without AV1", true, av1, true, false, false, true},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			skip, reason := shouldSkipTrack(tc.isScreen, tc.mimeType, tc.senderAV1, tc.receiverAV1, tc.hasOtherCameraCodec)
			require.Equal(t, tc.skip, skip)
			if skip {
				require.NotEmpty(t, reason)
			} else {
				require.Empty(t, reason)
			}
		})
	}
}

func TestCameraTrackSelection(t *testing.T) {
	vp8Idx := getTrackIndex(webrtc.MimeTypeVP8, SimulcastLevelDefault)
	av1Idx := getTrackIndex(webrtc.MimeTypeAV1, SimulcastLevelDefault)

	newSender := func(t *testing.T, mimeTypes ...string) *session {
		t.Helper()
		s := &session{outVideoTracks: make(map[string][]*webrtc.TrackLocalStaticRTP)}
		for _, mt := range mimeTypes {
			track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: mt}, "video", "stream")
			require.NoError(t, err)
			s.outVideoTracks[getTrackIndex(mt, SimulcastLevelDefault)] = []*webrtc.TrackLocalStaticRTP{track}
		}
		return s
	}

	t.Run("videoTrackIndexFor", func(t *testing.T) {
		tcs := []struct {
			name        string
			published   []string
			receiverAV1 bool
			expected    string
		}{
			{"dual-codec sender, AV1 receiver", []string{webrtc.MimeTypeVP8, webrtc.MimeTypeAV1}, true, av1Idx},
			{"dual-codec sender, non-AV1 receiver", []string{webrtc.MimeTypeVP8, webrtc.MimeTypeAV1}, false, vp8Idx},
			{"AV1 track only so far, non-AV1 receiver", []string{webrtc.MimeTypeAV1}, false, vp8Idx},
			{"VP8-only sender, AV1 receiver (MM-70762)", []string{webrtc.MimeTypeVP8}, true, vp8Idx},
			{"VP8-only sender, non-AV1 receiver", []string{webrtc.MimeTypeVP8}, false, vp8Idx},
		}
		for _, tc := range tcs {
			t.Run(tc.name, func(t *testing.T) {
				require.Equal(t, tc.expected, newSender(t, tc.published...).videoTrackIndexFor(tc.receiverAV1))
			})
		}
	})

	t.Run("hasOtherVideoTrackCodec", func(t *testing.T) {
		require.False(t, newSender(t).hasOtherVideoTrackCodec(webrtc.MimeTypeVP8))
		require.False(t, newSender(t).hasOtherVideoTrackCodec(webrtc.MimeTypeAV1))
		require.False(t, newSender(t, webrtc.MimeTypeVP8).hasOtherVideoTrackCodec(webrtc.MimeTypeVP8))
		require.True(t, newSender(t, webrtc.MimeTypeVP8).hasOtherVideoTrackCodec(webrtc.MimeTypeAV1))
		require.True(t, newSender(t, webrtc.MimeTypeAV1).hasOtherVideoTrackCodec(webrtc.MimeTypeVP8))
		require.True(t, newSender(t, webrtc.MimeTypeVP8, webrtc.MimeTypeAV1).hasOtherVideoTrackCodec(webrtc.MimeTypeAV1))
	})
}
