package maint

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/mac"
	"github.com/smallstep/nosql/database"
)

var AnyPrefix = netip.MustParsePrefix("0.0.0.0/0")

func ParseAcl(acl string) (Matcher, error) {
	str := strings.TrimSpace(acl)
	//Remove comment
	if len(str) > 1 {
		if i := strings.IndexRune(str[1:], '#'); i >= 0 {
			str = str[:i+1]
		}
	}
	parts := strings.Fields(str)
	if len(parts) == 0 {
		return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
	}

	i := 0
	matcher := Matcher{}
	hasDstMac := false
	switch parts[i] {
	default:
		return Matcher{}, fmt.Errorf("Invalid Action: '%s'", acl)
	case "permit", "deny":
		matcher.Action = parts[i]
	case "#permit", "#deny":
		matcher.Action = parts[i][1:]
		hasDstMac = true
	}

	i++
	if i >= len(parts) {
		return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
	}

	switch parts[i] {
	default:
		return Matcher{}, fmt.Errorf("Invalid Proto: '%s'", acl)
	case "tcp", "udp", "icmp":
		matcher.Proto = IpProtocol(parts[i])
	}

	i++
	if i >= len(parts) {
		return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
	}
	if parts[i] != "any" {
		return Matcher{}, fmt.Errorf("Invalid Src Address: '%s'", acl)
	}

	matcher.SrcNet = AnyPrefix
	i++
	if i >= len(parts) {
		return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
	}

	switch parts[i] {
	default:

		ip, err := netip.ParseAddr(parts[i])
		if err != nil {
			return Matcher{}, fmt.Errorf("Invalid Dst Address '%s': %w", acl, err)
		}

		i++
		if i >= len(parts) {
			return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
		}
		mask, err := netip.ParseAddr(parts[i])
		if err != nil {
			return Matcher{}, fmt.Errorf("Invalid Dst Address '%s': %w", acl, err)
		}

		if !mask.Is4() {
			return Matcher{}, fmt.Errorf("Invalid Dst Wildcard Invalid Syntax: '%s'", acl)
		}

		mask4 := mask.As4()
		for i, b := range mask4 {
			mask4[i] = ^b
		}

		one, _ := net.IPv4Mask(mask4[0], mask4[1], mask4[2], mask4[3]).Size()
		matcher.DstNet = netip.PrefixFrom(ip, one)
	case "any":
		matcher.DstNet = AnyPrefix
	case "host":
		i++
		if i >= len(parts) {
			return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
		}
		if hasDstMac {
			destMac, err := mac.NewFromString(parts[i])
			if err != nil {
				return Matcher{}, fmt.Errorf("Invalid Dst Mac '%s': %w", acl, err)
			}

			matcher.DstNet = AnyPrefix
			matcher.DstMac = destMac
			break
		}

		p, err := netip.ParsePrefix(parts[i] + "/32")
		if err != nil {
			return Matcher{}, fmt.Errorf("Invalid Dst Address '%s': %w", acl, err)
		}

		matcher.DstNet = p
	}

	i++
	if i < len(parts) {
		switch parts[i] {
		default:
			return Matcher{}, fmt.Errorf("Invalid port operation: '%s'", acl)
		case "eq":
			matcher.Op = parts[i]
			i++
			if i >= len(parts) {
				return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
			}
			port, err := strconv.ParseUint(parts[i], 10, 16)
			if err != nil {
				return Matcher{}, fmt.Errorf("Invalid port '%s': %w", acl, err)
			}
			matcher.Port = int(port)
		case "range":
			matcher.Op = parts[i]
			i++
			if i+1 >= len(parts) {
				return Matcher{}, fmt.Errorf("Invalid Syntax: '%s'", acl)
			}
			port, err := strconv.ParseUint(parts[i], 10, 16)
			if err != nil {
				return Matcher{}, fmt.Errorf("Invalid start port '%s': %w", acl, err)
			}
			matcher.Port = int(port)
			port, err = strconv.ParseUint(parts[i+1], 10, 16)
			if err != nil {
				return Matcher{}, fmt.Errorf("Invalid end port '%s': %w", acl, err)
			}
			matcher.EndPort = int(port)
			if matcher.Port > matcher.EndPort {
				return Matcher{}, fmt.Errorf("Invalid port range '%s': start port is greater than end port", acl)
			}
		}
	}

	return matcher, nil
}

type Matcher struct {
	Action  string
	DstMac  mac.Mac
	Op      string
	Proto   IpProtocol
	Port    int
	EndPort int
	SrcNet  netip.Prefix
	DstNet  netip.Prefix
}

func (m *Matcher) Matches(ne *NetworkEvent) bool {
	if m.Action == "deny" {
		return false
	}

	if m.Op == "range" {
		return m.Proto == ne.IpProtocol && m.SrcNet.Contains(ne.SourceIp) && m.matchDest(ne) &&
			(m.Port <= ne.DestPort && ne.DestPort <= m.EndPort)
	}

	return (m.Op == "" || m.Port == ne.DestPort) && m.Proto == ne.IpProtocol && m.SrcNet.Contains(ne.SourceIp) && m.matchDest(ne)
}

func (m *Matcher) matchDest(ne *NetworkEvent) bool {
	if m.DstMac.IsZero() {
		return m.DstNet.Contains(ne.DestIp)
	}

	if ne.DestInventoryitem == nil {
		return false
	}

	if len(ne.DestInventoryitem.ExternalIDS) == 0 {
		return false
	}

	// The inventory keeps the writer's case (e.g. from ip4log), mac.String() is lower case
	return strings.EqualFold(ne.DestInventoryitem.ExternalIDS[0], m.DstMac.String())
}

type Policy struct {
	EnforcementInfo []EnforcementInfo `json:"enforcement_info"`
	Acls            []string          `json:"acls"`
	Matchers        []Matcher         `json:"-"`
}

func (p *Policy) UpdateMatchers() {

	matchers := make([]Matcher, 0, len(p.Acls))
	for _, acl := range p.Acls {
		matcher, err := ParseAcl(acl)
		if err != nil {
			log.LogError(context.Background(), "UpdateMatcher ParseAcl error: "+err.Error())
			continue
		}

		matchers = append(matchers, matcher)
	}

	p.Matchers = matchers
}

const RolesPoliciesMapKey = "RolesPoliciesMap"

const RolesPoliciesMapSql = "SELECT value, expires_at FROM chi_cache WHERE `key` = ? AND expires_at != ?"

func UpdatePolicyMap(ctx context.Context, db *sql.DB) {
	ticker := time.NewTicker(time.Second)
	expires_at := float64(0)
	var stmt *sql.Stmt
	var err error
	stmt, err = db.PrepareContext(ctx, RolesPoliciesMapSql)
	for err != nil {
		log.LogError(ctx, "Cannot Prepare Statement: "+err.Error())
		time.Sleep(time.Second * 5)
		stmt, err = db.PrepareContext(ctx, RolesPoliciesMapSql)
	}

	defer stmt.Close()
loop:
	for {
		select {
		case <-ticker.C:
			data := []byte{}
			err = stmt.QueryRowContext(ctx, RolesPoliciesMapKey, expires_at).Scan(&data, &expires_at)
			if err == database.ErrNotFound {
				continue
			}

			if err != nil {
				time.Sleep(time.Second * 10)
				continue
			}

			lookup := &PolicyLookup{}
			err := json.Unmarshal(data, lookup)
			if err != nil {
				log.LogError(ctx, "Cannot UnMarshal PolicyLookup:"+err.Error())
				continue
			}

			lookup.UpdateMatchers()
			StorePolicyLookup(lookup)

		case <-ctx.Done():
			break loop
		}
	}
}

type PolicyLookup struct {
	ByRoles        map[string][]Policy
	NodesPolicies  map[string][]Policy
	ImplictPolices []Policy
}

// LookupWithRoles resolves the MAC and role enforcement info of an event whose
// node roles were already looked up, so callers can batch the role queries for
// many events (see UpdateNetworkEvents). The MAC policies of the source then
// destination are checked first, then the role policies of the source then
// destination. MAC policies are authoritative per side: when a node's MAC has
// policies but none match, that node's role policies are not checked, while
// the other node's still are. Implicit policies are not checked here:
// applyEnforcement checks them before calling it.
func (l PolicyLookup) LookupWithRoles(ne *NetworkEvent, srcMac, srcRole, dstMac, dstRole string) *EnforcementInfo {
	var srcFound, dstFound bool
	var ei *EnforcementInfo
	if ei, srcFound = l.LookupByMac(srcMac, ne); ei != nil {
		return ei
	}

	if ei, dstFound = l.LookupByMac(dstMac, ne); ei != nil {
		return ei
	}

	if !srcFound {
		if ei, _ = l.LookupByRoles(srcRole, ne); ei != nil {
			return ei
		}
	}

	if !dstFound {
		if ei, _ = l.LookupByRoles(dstRole, ne); ei != nil {
			return ei
		}
	}

	return nil
}

// LookupByRoles returns the enforcement info of the first policy of role
// matching ne. The boolean is true when role has at least one policy to look
// up, even if none of them matched.
func (l *PolicyLookup) LookupByRoles(role string, ne *NetworkEvent) (*EnforcementInfo, bool) {
	policies, ok := l.ByRoles[role]
	if !ok || len(policies) == 0 {
		return nil, false
	}

	return matchEnforcementInfo(policies, ne), true
}

// LookupByMac returns the enforcement info of the first policy of mac matching
// ne. The boolean is true when mac has at least one policy to look up, even
// if none of them matched: an empty policy list counts as no policies.
func (l *PolicyLookup) LookupByMac(mac string, ne *NetworkEvent) (*EnforcementInfo, bool) {
	policies, ok := l.NodesPolicies[macKey(mac)]
	if !ok || len(policies) == 0 {
		return nil, false
	}

	return matchEnforcementInfo(policies, ne), true
}

func matchEnforcementInfo(policies []Policy, ne *NetworkEvent) *EnforcementInfo {
	for _, policy := range policies {
		for _, match := range policy.Matchers {
			if match.Matches(ne) {
				if len(policy.EnforcementInfo) > 0 {
					return &policy.EnforcementInfo[0]
				}
			}
		}
	}
	return nil
}

func (l *PolicyLookup) LookupImplict(ne *NetworkEvent) *EnforcementInfo {
	return matchEnforcementInfo(l.ImplictPolices, ne)
}

// UpdateMatchers builds the ACL matchers of every policy and normalizes the
// NodesPolicies keys with macKey so LookupByMac ignores the MAC case. Keys
// that only differ by case are merged, their policies appended in sorted key
// order.
func (l *PolicyLookup) UpdateMatchers() {
	l.normalizeNodesPolicies()
	for _, v := range l.ByRoles {
		for i := range v {
			p := &v[i]
			p.UpdateMatchers()
		}
	}

	for _, v := range l.NodesPolicies {
		for i := range v {
			p := &v[i]
			p.UpdateMatchers()
		}
	}

	for i := range l.ImplictPolices {
		p := &l.ImplictPolices[i]
		p.UpdateMatchers()
	}
}

func (l *PolicyLookup) normalizeNodesPolicies() {
	if len(l.NodesPolicies) == 0 {
		return
	}

	keys := make([]string, 0, len(l.NodesPolicies))
	for k := range l.NodesPolicies {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	normalized := make(map[string][]Policy, len(l.NodesPolicies))
	for _, k := range keys {
		nk := macKey(k)
		normalized[nk] = append(normalized[nk], l.NodesPolicies[k]...)
	}
	l.NodesPolicies = normalized
}

var storePolicyLookup atomic.Value

func GetPolicyLookup() *PolicyLookup {
	return storePolicyLookup.Load().(*PolicyLookup)
}

func StorePolicyLookup(p *PolicyLookup) {
	storePolicyLookup.Store(p)
}

const nodeRolesLookupChunk = 1000

// macKey normalizes a MAC for the nodeRoles and NodesPolicies maps. node.mac
// is compared case-insensitively by MariaDB (utf8mb4_general_ci) but a Go map
// is not, and MACs filled in from ip4log keep whatever case the writer used.
func macKey(mac string) string {
	return strings.ToLower(mac)
}

// UpdateNetworkEvents sets the enforcement info of every event, resolving the
// node roles with one query per chunk of distinct MACs instead of two queries
// per event.
func UpdateNetworkEvents(ctx context.Context, db *sql.DB, events []*NetworkEvent) {
	macSet := make(map[string]struct{}, len(events))
	for _, ne := range events {
		if mac := inventoryMac(ne.SourceInventoryItem); mac != "" {
			macSet[macKey(mac)] = struct{}{}
		}

		if mac := inventoryMac(ne.DestInventoryitem); mac != "" {
			macSet[macKey(mac)] = struct{}{}
		}
	}

	macs := make([]string, 0, len(macSet))
	for mac := range macSet {
		macs = append(macs, mac)
	}

	roles, complete := nodeRoles(ctx, db, macs)
	if !complete {
		log.LogErrorf(ctx, "pfflow: node role lookup failed for part of this window; role-based policies are not applied to its %d network events, implicit and MAC policies still are", len(events))
	}

	applyEnforcement(GetPolicyLookup(), events, roles, complete)
}

// applyEnforcement sets the enforcement info of every event from the
// pre-resolved roles. Implicit policies are checked first for any event with a
// source MAC, then the MAC and role policies (see LookupWithRoles). When
// rolesComplete is false a role query failed for some chunk of MACs and an
// absent role can no longer be told from "no role": after the implicit
// policies, only the MAC policies, which do not depend on the lookup, are
// applied, and the role-based policies are skipped rather than evaluated with
// a role that may be wrong. Events then go out without enforcement info for
// this window, as they do when no policy matches.
func applyEnforcement(lookup *PolicyLookup, events []*NetworkEvent, roles map[string]string, rolesComplete bool) {
	for _, ne := range events {
		srcMac := inventoryMac(ne.SourceInventoryItem)
		dstMac := inventoryMac(ne.DestInventoryitem)
		if srcMac != "" {
			if ei := lookup.LookupImplict(ne); ei != nil {
				ne.EnforcementInfo = ei
				continue
			}
		}

		var ei *EnforcementInfo
		if rolesComplete {
			ei = lookup.LookupWithRoles(ne, srcMac, roles[macKey(srcMac)], dstMac, roles[macKey(dstMac)])
		} else if ei, _ = lookup.LookupByMac(srcMac, ne); ei == nil {
			ei, _ = lookup.LookupByMac(dstMac, ne)
		}

		if ei != nil {
			ne.EnforcementInfo = ei
		}
	}
}

// nodeRoles maps each known MAC (lower-cased, see macKey) to its role name
// ("" when the node has no role). MACs absent from the node table are absent
// from the result, which also yields "" on lookup, the same as the per-event
// query did. macs must already be macKey-normalized. The boolean is false
// when a chunk query failed, in which case up to nodeRolesLookupChunk MACs
// are missing from the map for a reason other than "unknown node".
func nodeRoles(ctx context.Context, db *sql.DB, macs []string) (map[string]string, bool) {
	if db == nil {
		return map[string]string{}, true
	}

	return queryStringPairs(ctx, db, "nodeRoles",
		`SELECT LOWER(node.mac), COALESCE(node_category.name, '') FROM node LEFT JOIN node_category ON node_category.category_id = node.category_id WHERE node.mac IN (`,
		macs, nodeRolesLookupChunk)
}

func init() {
	StorePolicyLookup(&PolicyLookup{})
}
