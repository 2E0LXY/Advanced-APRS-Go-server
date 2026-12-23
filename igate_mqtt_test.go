package main

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestOldMQTTConnectionCannotMarkReplacementOffline(t *testing.T) {
	key := "member|2E0LXY-10"
	oldConn := &mqttConn{}
	newConn := &mqttConn{}
	igatesMu.Lock()
	igates[key] = &IGateDevice{DeviceCall: "2E0LXY-10", Online: true, conn: newConn}
	igatesMu.Unlock()
	defer func() {
		igatesMu.Lock()
		delete(igates, key)
		igatesMu.Unlock()
	}()

	if markIGateOffline(key, oldConn) {
		t.Fatal("stale connection changed device state")
	}
	igatesMu.RLock()
	device := igates[key]
	online, owner := device.Online, device.conn
	igatesMu.RUnlock()
	if !online || owner != newConn {
		t.Fatalf("replacement connection lost: online=%v owner=%p", online, owner)
	}
}

func TestCurrentMQTTConnectionMarksDeviceOffline(t *testing.T) {
	key := "member|2E0LXY-9"
	conn := &mqttConn{}
	igatesMu.Lock()
	igates[key] = &IGateDevice{DeviceCall: "2E0LXY-9", Online: true, conn: conn}
	igatesMu.Unlock()
	defer func() {
		igatesMu.Lock()
		delete(igates, key)
		igatesMu.Unlock()
	}()

	if !markIGateOffline(key, conn) {
		t.Fatal("current connection did not change device state")
	}
	igatesMu.RLock()
	device := igates[key]
	online, owner := device.Online, device.conn
	igatesMu.RUnlock()
	if online || owner != nil {
		t.Fatalf("device still online: online=%v owner=%p", online, owner)
	}
}

func TestTelemetryDeviceFields(t *testing.T) {
	const (
		memberID = "telemetry-member"
		call     = "2E0LXY-7"
	)
	legacyTracker := `{"fw":"1.0","uptime":120,"heap":45000,"gps_fix":true,"sats":9,"speed_kph":48.5,
		"rx":3,"tx":4,"beacons":2,"batt_v":3.91,"batt_pct":72,"lat":53.68,"lon":-1.5,"alt":85}`
	newTracker := `{"device_type":"tracker","fw":"2.0","batt_v":4.1,"gps_fix":true,"lat":53.7,"lon":-1.6}`
	igate := `{"fw":"1.3","uptime":60,"heap":150000,"wifi_rssi":-60,"batt":4.0,
		"latitude":53.1,"longitude":-1.1,"position_source":"config","heard":[]}`
	fix, noFix := true, false

	tests := []struct {
		name     string
		payloads []string
		want     IGateDevice
	}{
		{
			name:     "legacy tracker",
			payloads: []string{legacyTracker},
			want: IGateDevice{DeviceType: "tracker", FW: "1.0", Uptime: 120, HeapFree: 45000,
				PacketsRx: 3, PacketsTx: 4, Battery: 3.91, BatteryPct: 72, Satellites: 9,
				GPSFix: &fix, SpeedKPH: 48.5, AltitudeM: 85, Beacons: 2,
				Latitude: 53.68, Longitude: -1.5, PositionSource: "GPS"},
		},
		{
			name:     "new tracker",
			payloads: []string{newTracker},
			want: IGateDevice{DeviceType: "tracker", FW: "2.0", Battery: 4.1, GPSFix: &fix,
				Latitude: 53.7, Longitude: -1.6, PositionSource: "GPS"},
		},
		{
			name:     "igate unchanged and typed",
			payloads: []string{igate},
			want: IGateDevice{DeviceType: "igate", FW: "1.3", Uptime: 60, HeapFree: 150000,
				WifiRSSI: -60, Battery: 4.0, Latitude: 53.1, Longitude: -1.1, PositionSource: "config"},
		},
		{
			name:     "canonical names win over aliases",
			payloads: []string{`{"batt":4.2,"batt_v":3.0,"latitude":51.5,"longitude":-0.1,"lat":10,"lon":20}`},
			want:     IGateDevice{DeviceType: "igate", Battery: 4.2, Latitude: 51.5, Longitude: -0.1},
		},
		{
			name: "out of range coordinates rejected",
			payloads: []string{
				`{"lat":53.5,"lon":-1.5}`,
				`{"lat":90.1,"lon":-1}`,
				`{"lat":10,"lon":-180.5}`,
				`{"lat":10}`,
				`{"lat":"10","lon":"10"}`,
			},
			want: IGateDevice{DeviceType: "igate", Latitude: 53.5, Longitude: -1.5, PositionSource: "GPS"},
		},
		{
			name: "no GPS fix retains position",
			payloads: []string{
				legacyTracker,
				`{"gps_fix":false,"sats":0,"speed_kph":0,"beacons":2,"batt_pct":70,"lat":0,"lon":0,"alt":0}`,
			},
			want: IGateDevice{DeviceType: "tracker", FW: "1.0", Uptime: 120, HeapFree: 45000,
				PacketsRx: 3, PacketsTx: 4, Battery: 3.91, BatteryPct: 70,
				GPSFix: &noFix, AltitudeM: 85, Beacons: 2,
				Latitude: 53.68, Longitude: -1.5, PositionSource: "GPS"},
		},
		{
			name:     "unknown device_type ignored and type kept",
			payloads: []string{newTracker, `{"device_type":"toaster"}`},
			want: IGateDevice{DeviceType: "tracker", FW: "2.0", Battery: 4.1, GPSFix: &fix,
				Latitude: 53.7, Longitude: -1.6, PositionSource: "GPS"},
		},
	}

	// The igate payload carries "heard", which writes the history file.
	withIGateHistoryTempDir(t)
	// Telemetry broadcasts to the owner, which needs an (empty) member store.
	memberStoreMu.Lock()
	oldStore := memberStore
	memberStore = &MemberStore{}
	memberStoreMu.Unlock()
	defer func() {
		memberStoreMu.Lock()
		memberStore = oldStore
		memberStoreMu.Unlock()
	}()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key := igateKey(memberID, call)
			igatesMu.Lock()
			igates[key] = &IGateDevice{DeviceCall: call, MemberID: memberID}
			igatesMu.Unlock()
			defer func() {
				igatesMu.Lock()
				delete(igates, key)
				igatesMu.Unlock()
			}()

			mc := &mqttConn{memberID: memberID, deviceCall: call}
			for _, payload := range tc.payloads {
				mc.mqttHandleTelemetry(payload)
			}

			igatesMu.RLock()
			got := *igates[key]
			igatesMu.RUnlock()
			if got.LastSeen == 0 {
				t.Fatal("telemetry did not update last_seen")
			}
			want := tc.want
			want.DeviceCall, want.MemberID, want.LastSeen = call, memberID, got.LastSeen
			if !reflect.DeepEqual(got, want) {
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(want)
				t.Fatalf("got  %s\nwant %s", gotJSON, wantJSON)
			}
		})
	}
}

// encoding/json cannot produce non-finite numbers, so exercise the guard directly.
func TestNonFiniteAliasCoordinatesRejected(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		d := &IGateDevice{Latitude: 1, Longitude: 2}
		applyTelemetryPosition(d, map[string]interface{}{"lat": bad, "lon": 3.0})
		applyTelemetryPosition(d, map[string]interface{}{"lat": 3.0, "lon": bad})
		if d.Latitude != 1 || d.Longitude != 2 {
			t.Fatalf("%v accepted: %v, %v", bad, d.Latitude, d.Longitude)
		}
	}
}

func TestDeviceTypeAlwaysEmittedAndGPSFixOptional(t *testing.T) {
	absent, _ := json.Marshal(IGateDevice{DeviceType: "igate"})
	if s := string(absent); !strings.Contains(s, `"device_type":"igate"`) || strings.Contains(s, "gps_fix") {
		t.Fatalf("unexpected JSON: %s", s)
	}
	noFix := false
	reported, _ := json.Marshal(IGateDevice{GPSFix: &noFix})
	if !strings.Contains(string(reported), `"gps_fix":false`) {
		t.Fatalf("gps_fix false omitted: %s", reported)
	}
}
