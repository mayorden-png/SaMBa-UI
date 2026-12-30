// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

type processActivity struct {
	DiskReason string                   `json:"disk_reason,omitempty"`
	Network    *appTransfer             `json:"network,omitempty"`
	Name       string                   `json:"name"`
	MediaOpen  bool                     `json:"media_open"`
	Read       *float64                 `json:"read,omitempty"`
	Write      *float64                 `json:"write,omitempty"`
	Periods    map[string]processVolume `json:"periods,omitempty"`
}

type processVolume struct {
	Read  uint64 `json:"read"`
	Write uint64 `json:"write"`
}

type smbPeer struct {
	IP      string      `json:"ip"`
	Online  bool        `json:"online"`
	Network appTransfer `json:"network"`
}

type appTransfer struct {
	Torrents     int                  `json:"torrents,omitempty"`
	Peers        []smbPeer            `json:"peers,omitempty"`
	Down         *float64             `json:"down,omitempty"`
	Up           *float64             `json:"up,omitempty"`
	Periods      map[string]netVolume `json:"periods,omitempty"`
	Reason       string               `json:"reason,omitempty"`
	VolumeReason string               `json:"volume_reason,omitempty"`
}
type netVolume struct {
	Received *uint64 `json:"received"`
	Sent     *uint64 `json:"sent"`
}
