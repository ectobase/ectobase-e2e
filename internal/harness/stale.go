// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StaleClusters returns the names among `kind get clusters`' lines that
// start with ClusterPrefix: the suite's, or another ectobase run's (core's
// kind smoke), which would compete for the host.
func StaleClusters(kindGetClusters string) []string {
	var out []string
	for _, l := range strings.Split(kindGetClusters, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, ClusterPrefix) {
			out = append(out, l)
		}
	}
	return out
}

// ectobaseLink matches the evpn agent's devices (
// https://evpn.ectobase.dev/how-it-works/host/#devices): br-<vni> and vx-<vni> with a VNI of at most
// 5 digits, and its taps, ecto<11 hex digits>. Docker's network bridges,
// br-<12 hex digits>, do not match. The taps of OVN's agent are
// ovn-<11 hex digits>.
var (
	ectobaseLink = regexp.MustCompile(`^(br-[0-9]{1,5}|vx-[0-9]{1,5}|(ecto|ovn-)[0-9a-f]{11})$`)
	ectobaseTap  = regexp.MustCompile(`^(ecto|ovn-)[0-9a-f]{11}$`)
)

// IsEctobaseLink reports whether a network device is named like one of
// a network provider's agent.
func IsEctobaseLink(name string) bool { return ectobaseLink.MatchString(name) }

// IsEctobaseTap reports whether a network device is named like a tap of
// a network provider's agent.
func IsEctobaseTap(name string) bool { return ectobaseTap.MatchString(name) }

// ParseLinkNames returns the device names of `ip -o link show` output
// ("<index>: <name>[@<peer>]: <flags> …", one device per line).
func ParseLinkNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, ": ")
		if i < 0 {
			continue
		}
		rest := line[i+2:]
		j := strings.Index(rest, ":")
		if j < 0 {
			continue
		}
		name, _, _ := strings.Cut(rest[:j], "@")
		names = append(names, name)
	}
	return names
}

// HostLinks returns the devices named like the evpn agent's of this process's network
// namespace, from sysfs (normally "/sys"), sorted.
func HostLinks(sysfs string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(sysfs, "class", "net"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if IsEctobaseLink(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// RBDMapping is a krbd mapping, from the world-readable attributes of
// /sys/bus/rbd/devices/<id> (config_info, which names the client, is
// root's only).
type RBDMapping struct {
	ID, Pool, Namespace, Image, ClientID string
	// ClientAddr is the client's address, "<ip>:<port>/<nonce>". The IP is made
	// up for the attachment's credential (
	// https://ceph.ectobase.dev/how-it-works/fencing/#fence) and says nothing of the host: see PluginClients.
	ClientAddr string
	// ReadOnly: the mapping takes no write (a migration target's until its
	// promotion).
	ReadOnly bool
	// NoDevice: the mapping has no block device, so ReadOnly is not known. The
	// kernel adds the device after the mapping and removes it before.
	NoDevice bool
}

// MappingState is what a client's mapping was from First to Last: "writable",
// "read-only" or "without a device".
type MappingState struct {
	Client, Addr, State string
	First, Last         time.Time
}

func (s MappingState) String() string {
	const clock = "15:04:05.000"
	return fmt.Sprintf("%s (%s) %s %s to %s", s.Client, s.Addr, s.State, s.First.Format(clock), s.Last.Format(clock))
}

// MappingStates are what the clients of a volume's mappings were over many samples.
type MappingStates []MappingState

// Writable takes the sample ms of at, and returns the clients of those mappings
// that take writes. One without a block device counts as what it was last seen to
// be, and as one that does if it never was: Known corrects that at the end.
func (s *MappingStates) Writable(at time.Time, ms []RBDMapping) []string {
	var out []string
	for _, m := range ms {
		state := "writable"
		if m.NoDevice {
			state = "without a device"
		} else if m.ReadOnly {
			state = "read-only"
		}
		last, readOnly := -1, false
		for i, was := range *s {
			if was.Client == m.ClientID {
				last = i
				if was.State != "without a device" {
					readOnly = was.State == "read-only"
				}
			}
		}
		if last >= 0 && (*s)[last].State == state {
			(*s)[last].Last = at
		} else {
			*s = append(*s, MappingState{Client: m.ClientID, Addr: m.ClientAddr, State: state, First: at, Last: at})
		}
		if !m.NoDevice {
			readOnly = m.ReadOnly
		}
		if !readOnly {
			out = append(out, m.ClientID)
		}
	}
	return out
}

// Known is w, made by Writable of the same samples, with what later ones showed: a
// mapping seen first before it had its block device, and read-only once it had it,
// took no write before either.
func (s MappingStates) Known(w HolderStates) HolderStates {
	early := map[string]MappingState{}
	seen := map[string]int{}
	for _, m := range s {
		seen[m.Client]++
		switch {
		case seen[m.Client] == 1 && m.State == "without a device":
			early[m.Client] = m
		case seen[m.Client] == 2 && m.State != "read-only":
			delete(early, m.Client)
		}
	}
	for c := range early {
		if seen[c] == 1 {
			delete(early, c) // never seen with its device
		}
	}
	w.States = slices.Clone(w.States)
	for i, st := range w.States {
		w.States[i].Clients = slices.DeleteFunc(slices.Clone(st.Clients), func(c string) bool {
			m, ok := early[c]
			return ok && !st.First.Before(m.First) && !st.Last.After(m.Last)
		})
	}
	return w
}

// BlockEntry is the entry on Ceph's blocklist that cuts off every client of m's
// credential: its address with any port and nonce ("" when m has none).
func (m RBDMapping) BlockEntry() string {
	ap, _, _ := strings.Cut(m.ClientAddr, "/")
	a, err := netip.ParseAddrPort(ap)
	if err != nil {
		return ""
	}
	return netip.AddrPortFrom(a.Addr(), 0).String() + "/0"
}

// ListRBDMappings lists the host's krbd mappings under sysfs (normally
// "/sys"), by id; none when rbd is not loaded. krbd mappings are global:
// every kind node's mappings are the host's. One that goes while it is read is
// left out: the kernel takes the attributes away after the block device, so it
// writes no more. One that cannot be read for another reason stays in the list.
func ListRBDMappings(sysfs string) ([]RBDMapping, error) {
	dir := filepath.Join(sysfs, "bus", "rbd", "devices")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	read := func(id, attr string) string {
		b, err := os.ReadFile(filepath.Join(dir, id, attr))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	var out []RBDMapping
	for _, e := range entries {
		id := e.Name()
		ro, known := readOnlyRBD(sysfs, id)
		m := RBDMapping{ID: id, Pool: read(id, "pool"), Namespace: read(id, "pool_ns"), Image: read(id, "name"), ClientAddr: read(id, "client_addr"), ReadOnly: ro, NoDevice: !known}
		// Read last: while it is there, the others were too.
		client, err := os.ReadFile(filepath.Join(dir, id, "client_id"))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENODEV) {
			continue
		}
		m.ClientID = strings.TrimSpace(string(client))
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i].ID)
		b, _ := strconv.Atoi(out[j].ID)
		return a < b
	})
	return out, nil
}

// readOnlyRBD reports whether the block device of the krbd mapping id is
// read-only; known is false if there is no such device.
func readOnlyRBD(sysfs, id string) (ro, known bool) {
	b, err := os.ReadFile(filepath.Join(sysfs, "block", "rbd"+id, "ro"))
	return err == nil && strings.TrimSpace(string(b)) == "1", err == nil
}

// SuiteMappings are the mappings of the suite's Ceph pool.
func SuiteMappings(ms []RBDMapping) []RBDMapping {
	var out []RBDMapping
	for _, m := range ms {
		if m.Pool == CephPool {
			out = append(out, m)
		}
	}
	return out
}
