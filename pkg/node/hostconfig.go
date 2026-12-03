package node

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/mlvea/darwin-node/pkg/hostconfig"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// hostConfigKick asks NotifyNodeStatus to publish again. The buffer keeps
// one wake-up so a probe that finishes before the publisher is listening
// is not lost, and a burst of annotation events does not queue up.
var hostConfigKick = make(chan struct{}, 1)

func kickHostConfigPublish() {
	select {
	case hostConfigKick <- struct{}{}:
	default:
	}
}

// hostConfigRecompute asks the fingerprint loop to sample again. Annotation
// changes use it so a desired hash is compared with a fresh probe, without
// waiting for that probe before the condition is republished.
var hostConfigRecompute = make(chan struct{}, 1)

func kickHostConfigRecompute() {
	select {
	case hostConfigRecompute <- struct{}{}:
	default:
	}
}

// hostConfigState is the latest fingerprint and the operator's desired
// annotations. apply merges them onto a node snapshot. It does not probe.
type hostConfigState struct {
	mu         sync.Mutex
	report     hostconfig.Report
	desired    string
	desiredRaw string
	comps      map[string]string
	bad        bool
	ring       string
	version    string
	proto      string
	last       corev1.NodeCondition
	haveLast   bool
	gauge      func(float64)
}

var hostConfigPubs sync.Map // *StatusProvider -> *hostConfigState

// bindHostConfig attaches st to p. A nil provider is ignored. The
// snapshot hook no-ops until this is called, so existing publishes are
// unchanged.
func bindHostConfig(p *StatusProvider, st *hostConfigState) {
	if p == nil || st == nil {
		return
	}
	hostConfigPubs.Store(p, st)
}

func publishHostConfig(p *StatusProvider, n *corev1.Node) {
	if p == nil || n == nil {
		return
	}
	v, ok := hostConfigPubs.Load(p)
	if !ok {
		return
	}
	v.(*hostConfigState).apply(n)
}

func (st *hostConfigState) apply(n *corev1.Node) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if n.Labels == nil {
		n.Labels = map[string]string{}
	}
	if n.Annotations == nil {
		n.Annotations = map[string]string{}
	}
	setLabel(n, hostconfig.LabelAgentVersion, hostconfig.SanitizeLabelValue(st.version))
	setLabel(n, hostconfig.LabelRolloutRing, hostconfig.SanitizeLabelValue(st.ring))
	proto := st.proto
	wire := ""
	if st.report.Ready {
		if st.report.GuestProto != "" {
			proto = st.report.GuestProto
		}
		wire = st.report.WireMajor
		setLabel(n, hostconfig.LabelConfigHash, hostconfig.SanitizeLabelValue(st.report.Prefix))
		setLabel(n, hostconfig.LabelHostOSBuild, hostconfig.SanitizeLabelValue(st.report.OSBuild))
		setLabel(n, hostconfig.LabelHostOSVersion, hostconfig.SanitizeLabelValue(st.report.OSVersion))
		if st.report.Hash != "" {
			n.Annotations[hostconfig.AnnAppliedConfigHash] = st.report.Hash
		}
	}
	setLabel(n, hostconfig.LabelSupervisorWire, hostconfig.SanitizeLabelValue(wire))
	if proto != "" {
		n.Annotations[hostconfig.AnnGuestProtoRange] = proto
	}

	v := hostconfig.Decide(st.report, st.desired, st.comps, st.bad)
	now := metav1.Now()
	cond := corev1.NodeCondition{
		Type:               corev1.NodeConditionType(hostconfig.ConditionHostConfig),
		Status:             conditionStatusOf(v.Status),
		Reason:             v.Reason,
		Message:            v.Message,
		LastHeartbeatTime:  now,
		LastTransitionTime: now,
	}
	if st.haveLast && st.last.Status == cond.Status && !st.last.LastTransitionTime.IsZero() {
		cond.LastTransitionTime = st.last.LastTransitionTime
	}
	st.last = cond
	st.haveLast = true
	upsertCondition(n, cond)
	if st.gauge != nil {
		if cond.Status == corev1.ConditionTrue {
			st.gauge(1)
		} else {
			st.gauge(0)
		}
	}
}

func (st *hostConfigState) noteAnnotations(ann map[string]string) {
	if ann == nil {
		ann = map[string]string{}
	}
	hash := strings.TrimSpace(ann[hostconfig.AnnDesiredConfigHash])
	raw := strings.TrimSpace(ann[hostconfig.AnnDesiredComponents])
	comps, err := parseDesiredComponents(raw)
	st.mu.Lock()
	same := hash == st.desired && raw == st.desiredRaw
	st.desired = hash
	st.desiredRaw = raw
	st.bad = err != nil
	if err == nil {
		st.comps = comps
	}
	st.mu.Unlock()
	if !same {
		kickHostConfigPublish()
		kickHostConfigRecompute()
	}
}

func parseDesiredComponents(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

func setLabel(n *corev1.Node, key, val string) {
	if val == "" {
		delete(n.Labels, key)
		return
	}
	n.Labels[key] = val
}

func conditionStatusOf(s string) corev1.ConditionStatus {
	switch s {
	case string(corev1.ConditionTrue):
		return corev1.ConditionTrue
	case string(corev1.ConditionFalse):
		return corev1.ConditionFalse
	default:
		return corev1.ConditionUnknown
	}
}

func upsertCondition(n *corev1.Node, cond corev1.NodeCondition) {
	for i := range n.Status.Conditions {
		if n.Status.Conditions[i].Type == cond.Type {
			n.Status.Conditions[i] = cond
			return
		}
	}
	n.Status.Conditions = append(n.Status.Conditions, cond)
}
