package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

const (
	// ReasonEgressOnlyNodeV1 is the Warning reason when a Service selector
	// or an ingress NetworkPolicy selects a pod on this node. v1 does not
	// reject the pod.
	ReasonEgressOnlyNodeV1 = "EgressOnlyNodeV1"
	// EgressOnlyMessage is the event message for ReasonEgressOnlyNodeV1.
	EgressOnlyMessage = "darwin-node v1 pods are egress-only and cannot serve as Service ingress backends"
)

// StartEgressOnlyWarnings watches Services and NetworkPolicies and records
// one Warning per matching pod on this node. stop cancels the watch and
// waits for it to finish. A nil provider or client does nothing. CreatePod
// is not involved: a match is not an admission rejection.
func StartEgressOnlyWarnings(ctx context.Context, p *Provider, client kubernetes.Interface) func() {
	return startEgressOnlyWarnings(ctx, p, client, egressWatchConfig{})
}

type egressWatchConfig struct {
	Debounce time.Duration
	OnSync   func(emitted int)
}

type egressWatch struct {
	p        *Provider
	client   kubernetes.Interface
	debounce time.Duration
	onSync   func(emitted int)
	seen     map[string]struct{}
	kicks    chan struct{}
	seq      atomic.Uint64
}

func startEgressOnlyWarnings(ctx context.Context, p *Provider, client kubernetes.Interface, cfg egressWatchConfig) func() {
	if p == nil || client == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	debounce := cfg.Debounce
	if debounce <= 0 {
		debounce = 50 * time.Millisecond
	}
	w := &egressWatch{
		p:        p,
		client:   client,
		debounce: debounce,
		onSync:   cfg.OnSync,
		seen:     map[string]struct{}{},
		kicks:    make(chan struct{}, 1),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func (w *egressWatch) run(ctx context.Context) {
	factory := informers.NewSharedInformerFactory(w.client, 0)
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { w.kick() },
		UpdateFunc: func(any, any) { w.kick() },
		DeleteFunc: func(any) { w.kick() },
	}
	watched := []cache.SharedInformer{
		factory.Core().V1().Pods().Informer(),
		factory.Core().V1().Services().Informer(),
		factory.Networking().V1().NetworkPolicies().Informer(),
	}
	for _, inf := range watched {
		if _, err := inf.AddEventHandler(handler); err != nil {
			w.note("kubernetes watch: " + err.Error())
			return
		}
	}
	factory.Start(ctx.Done())
	synced := factory.WaitForCacheSync(ctx.Done())
	if ctx.Err() != nil {
		return
	}
	for _, ok := range synced {
		if !ok {
			w.note("kubernetes watch: cache did not sync")
			return
		}
	}
	w.loop(ctx, factory)
}

func (w *egressWatch) loop(ctx context.Context, factory informers.SharedInformerFactory) {
	var timer *time.Timer
	var timerC <-chan time.Time
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(w.debounce)
		} else if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
			timer.Reset(w.debounce)
		} else {
			timer.Reset(w.debounce)
		}
		timerC = timer.C
	}
	arm()
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-w.kicks:
			arm()
		case <-timerC:
			timerC = nil
			w.sync(factory)
		}
	}
}

func (w *egressWatch) kick() {
	select {
	case w.kicks <- struct{}{}:
	default:
	}
}

func (w *egressWatch) sync(factory informers.SharedInformerFactory) {
	everything := labels.Everything()
	pods, errPods := factory.Core().V1().Pods().Lister().List(everything)
	svcs, errSvcs := factory.Core().V1().Services().Lister().List(everything)
	pols, errPols := factory.Networking().V1().NetworkPolicies().Lister().List(everything)
	if errPods != nil || errSvcs != nil || errPols != nil {
		w.finishSync(0)
		return
	}
	w.finishSync(w.consider(pods, svcs, pols))
}

func (w *egressWatch) finishSync(emitted int) {
	if w.onSync != nil {
		w.onSync(emitted)
	}
}

type egressHit struct {
	pod   *corev1.Pod
	match netpolicy.IngressMatch
}

// consider emits a warning for each new (pod, object) match and forgets
// pairs that no longer match, so a later match warns again.
func (w *egressWatch) consider(pods []*corev1.Pod, svcs []*corev1.Service, pols []*networkingv1.NetworkPolicy) int {
	if w == nil {
		return 0
	}
	current := map[string]egressHit{}
	for _, pod := range pods {
		if !w.onNode(pod) {
			continue
		}
		for _, match := range netpolicy.IngressSelections(pod, svcs, pols) {
			current[egressKey(pod, match)] = egressHit{pod: pod, match: match}
		}
	}
	emitted := 0
	for key, hit := range current {
		if _, ok := w.seen[key]; ok {
			continue
		}
		w.emit(hit.pod, hit.match)
		emitted++
	}
	next := make(map[string]struct{}, len(current))
	for key := range current {
		next[key] = struct{}{}
	}
	w.seen = next
	return emitted
}

func (w *egressWatch) onNode(pod *corev1.Pod) bool {
	if w == nil || w.p == nil || pod == nil {
		return false
	}
	if pod.Spec.NodeName == "" || w.p.cfg.NodeName == "" {
		return false
	}
	return pod.Spec.NodeName == w.p.cfg.NodeName
}

func egressKey(pod *corev1.Pod, match netpolicy.IngressMatch) string {
	uid := ""
	if pod != nil {
		uid = string(pod.UID)
	}
	return uid + "\x00" + match.Kind + "\x00" + match.Namespace + "\x00" + match.Name + "\x00" + match.UID
}

func (w *egressWatch) emit(pod *corev1.Pod, match netpolicy.IngressMatch) {
	if w == nil || w.p == nil || pod == nil {
		return
	}
	if w.p.events != nil {
		w.p.events.Warn(context.Background(), ReasonEgressOnlyNodeV1, EgressOnlyMessage)
	}
	client := w.p.kubeClient()
	if client == nil {
		return
	}
	ns := pod.Namespace
	if ns == "" {
		ns = metav1.NamespaceDefault
	}
	now := time.Now()
	seq := w.seq.Add(1)
	ev := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      egressEventName(pod.Name, seq),
			Namespace: ns,
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:       "Pod",
			Namespace:  ns,
			Name:       pod.Name,
			UID:        pod.UID,
			APIVersion: "v1",
		},
		Related: &corev1.ObjectReference{
			Kind:       match.Kind,
			Namespace:  match.Namespace,
			Name:       match.Name,
			UID:        k8stypes.UID(match.UID),
			APIVersion: egressAPIVersion(match.Kind),
		},
		Reason:              ReasonEgressOnlyNodeV1,
		Message:             EgressOnlyMessage,
		Type:                corev1.EventTypeWarning,
		Source:              corev1.EventSource{Component: ComponentName, Host: w.p.cfg.NodeName},
		FirstTimestamp:      metav1.NewTime(now),
		LastTimestamp:       metav1.NewTime(now),
		EventTime:           metav1.NewMicroTime(now),
		Count:               1,
		ReportingController: ComponentName,
		ReportingInstance:   w.p.cfg.NodeName,
		Action:              ReasonEgressOnlyNodeV1,
	}
	ectx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := client.CoreV1().Events(ns).Create(ectx, ev, metav1.CreateOptions{}); err != nil {
		w.note(fmt.Sprintf("kubernetes event: %v", err))
	}
}

func (w *egressWatch) note(message string) {
	if w != nil && w.p != nil && w.p.events != nil {
		w.p.events.Warn(context.Background(), ReasonEgressOnlyNodeV1, message)
	}
}

func egressAPIVersion(kind string) string {
	if kind == "NetworkPolicy" {
		return "networking.k8s.io/v1"
	}
	return "v1"
}

func egressEventName(podName string, seq uint64) string {
	base := strings.Trim(podName, ".-")
	if base == "" {
		base = "pod"
	}
	name := fmt.Sprintf("%s.egress%x", base, seq)
	if len(name) > 253 {
		name = strings.Trim(name[len(name)-253:], ".-")
	}
	if name == "" {
		return fmt.Sprintf("egress%x", seq)
	}
	return name
}
