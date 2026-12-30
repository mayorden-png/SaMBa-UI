// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import (
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

const presenceActive = 45 * time.Second
const presenceRetain = 30 * time.Minute
const presenceLimit = 100

type panelClient struct {
	IP, Access, Device, Browser, Role string
	FirstSeen, LastSeen               time.Time
	Active                            bool
}

type presenceSnapshot struct {
	Active  int           `json:"active"`
	Clients []panelClient `json:"clients,omitempty"`
}

type clientActivity struct {
	mu      sync.Mutex
	clients map[[4]string]panelClient
}

func accessNetwork(addr netip.Addr) string {
	switch {
	case addr.IsLoopback():
		return "SSH-туннель"
	case addr.IsPrivate():
		return "Частная сеть"
	default:
		return "Сеть не определена"
	}
}

func deviceFromAgent(agent string) (device, browser string) {
	device, browser = "Не определено", "Не определён"
	for _, candidate := range [][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"}, {"Macintosh", "Mac"}, {"Linux", "Linux"}} {
		if strings.Contains(agent, candidate[0]) {
			device = candidate[1]
			break
		}
	}
	for _, candidate := range [][2]string{{"YaBrowser/", "Яндекс Браузер"}, {"Edg/", "Edge"}, {"EdgiOS/", "Edge"}, {"EdgA/", "Edge"}, {"FxiOS/", "Firefox"}, {"Firefox/", "Firefox"}, {"OPR/", "Opera"}, {"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}} {
		if strings.Contains(agent, candidate[0]) {
			browser = candidate[1]
			break
		}
	}
	return device, browser
}

func (a *clientActivity) update(r *http.Request, admin bool, now time.Time) presenceSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.clients == nil {
		a.clients = make(map[[4]string]panelClient)
	}
	var oldest [4]string
	var oldestAt time.Time
	for key, value := range a.clients {
		if now.Sub(value.LastSeen) > presenceRetain {
			delete(a.clients, key)
		} else if oldestAt.IsZero() || value.LastSeen.Before(oldestAt) {
			oldest, oldestAt = key, value.LastSeen
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if addr, parseErr := netip.ParseAddr(ip); err == nil && parseErr == nil {
		addr = addr.Unmap()
		device, browser := deviceFromAgent(r.UserAgent())
		protocol := "HTTP"
		if r.TLS != nil {
			protocol = "HTTPS"
		}
		key := [4]string{addr.String(), device, browser, protocol}
		entry, known := a.clients[key]
		if !known {
			if len(a.clients) == presenceLimit {
				delete(a.clients, oldest)
			}
			entry = panelClient{IP: addr.String(), Access: accessNetwork(addr) + " · " + protocol,
				Device: device, Browser: browser, FirstSeen: now}
		}
		entry.Role = "Просмотр"
		if admin {
			entry.Role = "Администратор"
		}
		entry.LastSeen = now
		a.clients[key] = entry
	}
	var result presenceSnapshot
	for _, entry := range a.clients {
		entry.Active = now.Sub(entry.LastSeen) <= presenceActive
		if entry.Active {
			result.Active++
		}
		if admin {
			result.Clients = append(result.Clients, entry)
		}
	}
	sort.Slice(result.Clients, func(i, j int) bool { return result.Clients[i].LastSeen.After(result.Clients[j].LastSeen) })
	return result
}

func (s *Server) isPanelAdmin(r *http.Request) bool {
	return s.web != nil && s.web.singleAdmin && s.web.sessionUser(r) != ""
}

func (s *Server) panelPresence(w http.ResponseWriter, r *http.Request) {
	answer(w, s.presence.update(r, s.isPanelAdmin(r), time.Now()), nil)
}
