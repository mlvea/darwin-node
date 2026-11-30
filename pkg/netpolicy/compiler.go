package netpolicy

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// Source is the cluster feed Compiler watches. List must be safe to call
// after Start returns. Events coalesces: a full buffer means a compile
// is already pending.
type Source interface {
	Start(ctx context.Context) error
	Events() <-chan struct{}
	List(ctx context.Context) (World, error)
}

// SnapshotSource emits one snapshot per pod when the compiled hash changes.
type SnapshotSource interface {
	Snapshots() <-chan Snapshot
	Run(ctx context.Context)
}

// Compiler debounces Source and emits a snapshot per pod. Unchanged
// inputs produce no send. Run is called once.
type Compiler struct {
	src      Source
	opt      Options
	debounce time.Duration
	out      chan Snapshot

	mu   sync.Mutex
	gen  map[string]podGen
	stop sync.Once
}

type podGen struct {
	hash string
	gen  int64
}

// NewCompiler returns a compiler that does not start until Run.
func NewCompiler(src Source, opt Options) *Compiler {
	debounce := opt.Debounce
	if debounce <= 0 {
		debounce = DefaultDebounce
	}
	return &Compiler{
		src:      src,
		opt:      opt,
		debounce: debounce,
		out:      make(chan Snapshot, 32),
		gen:      map[string]podGen{},
	}
}

// Snapshots is the stream of changed snapshots. It is closed when Run
// returns.
func (c *Compiler) Snapshots() <-chan Snapshot {
	if c == nil {
		return nil
	}
	return c.out
}

// Run starts the source, compiles after each quiet period, and returns
// when ctx is cancelled or the source cannot start. A nil source returns
// immediately.
func (c *Compiler) Run(ctx context.Context) {
	if c == nil {
		return
	}
	defer c.stop.Do(func() { close(c.out) })
	if ctx == nil {
		ctx = context.Background()
	}
	if c.src == nil {
		c.onError(errors.New("netpolicy: nil source"))
		return
	}
	if err := c.src.Start(ctx); err != nil {
		c.onError(err)
		return
	}
	c.loop(ctx)
}

func (c *Compiler) loop(ctx context.Context) {
	events := c.src.Events()
	var timer *time.Timer
	var timerC <-chan time.Time
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(c.debounce)
		} else if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
			timer.Reset(c.debounce)
		} else {
			timer.Reset(c.debounce)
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
		case _, ok := <-events:
			if !ok {
				return
			}
			arm()
		case <-timerC:
			timerC = nil
			c.compileAll(ctx)
		}
	}
}

func (c *Compiler) compileAll(ctx context.Context) {
	world, err := c.src.List(ctx)
	if err != nil {
		c.onError(err)
		c.onCycle(0)
		return
	}
	pods := make([]*corev1.Pod, 0, len(world.Pods))
	for _, pod := range world.Pods {
		if c.include(pod) {
			pods = append(pods, pod)
		}
	}
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace == pods[j].Namespace {
			return pods[i].Name < pods[j].Name
		}
		return pods[i].Namespace < pods[j].Namespace
	})
	seen := make(map[string]struct{}, len(pods))
	for _, pod := range pods {
		key := pod.Namespace + "/" + pod.Name
		seen[key] = struct{}{}
		snap, err := Compile(pod, world, c.opt)
		if err != nil {
			c.onError(err)
			continue
		}
		c.maybeEmit(ctx, key, snap)
	}
	c.mu.Lock()
	for key := range c.gen {
		if _, ok := seen[key]; !ok {
			delete(c.gen, key)
		}
	}
	c.mu.Unlock()
	c.onCycle(len(pods))
}

func (c *Compiler) include(pod *corev1.Pod) bool {
	if pod == nil || pod.Name == "" {
		return false
	}
	if c.opt.NodeName == "" {
		return true
	}
	return pod.Spec.NodeName == c.opt.NodeName
}

func (c *Compiler) maybeEmit(ctx context.Context, key string, snap Snapshot) {
	c.mu.Lock()
	state := c.gen[key]
	if state.hash != "" && state.hash == snap.Hash {
		c.mu.Unlock()
		c.onCompiled(snap, false)
		return
	}
	state.gen++
	state.hash = snap.Hash
	c.gen[key] = state
	snap.Generation = state.gen
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return
	case c.out <- snap:
	}
	c.onCompiled(snap, true)
}

func (c *Compiler) onCompiled(snap Snapshot, emitted bool) {
	if c.opt.OnCompiled != nil {
		c.opt.OnCompiled(snap, emitted)
	}
}

func (c *Compiler) onCycle(pods int) {
	if c.opt.OnCycle != nil {
		c.opt.OnCycle(pods)
	}
}

func (c *Compiler) onError(err error) {
	if err != nil && c.opt.OnError != nil {
		c.opt.OnError(err)
	}
}

// InformerSource lists pods, namespaces, services, nodes, NetworkPolicies,
// and EndpointSlices from a client-go factory.
type InformerSource struct {
	client  kubernetes.Interface
	resync  time.Duration
	factory informers.SharedInformerFactory
	events  chan struct{}

	mu      sync.Mutex
	started bool
}

// NewInformerSource builds a source. Start registers the informers.
// resync of 0 disables resync.
func NewInformerSource(client kubernetes.Interface, resync time.Duration) *InformerSource {
	return &InformerSource{
		client: client,
		resync: resync,
		events: make(chan struct{}, 1),
	}
}

// Start blocks until the caches sync or ctx is cancelled.
func (s *InformerSource) Start(ctx context.Context) error {
	if s == nil || s.client == nil {
		return errors.New("netpolicy: nil informer client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return nil
	}
	s.factory = informers.NewSharedInformerFactory(s.client, s.resync)
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { s.notify() },
		UpdateFunc: func(any, any) { s.notify() },
		DeleteFunc: func(any) { s.notify() },
	}
	informersToWatch := []cache.SharedInformer{
		s.factory.Core().V1().Pods().Informer(),
		s.factory.Core().V1().Namespaces().Informer(),
		s.factory.Core().V1().Services().Informer(),
		s.factory.Core().V1().Nodes().Informer(),
		s.factory.Networking().V1().NetworkPolicies().Informer(),
		s.factory.Discovery().V1().EndpointSlices().Informer(),
	}
	for _, inf := range informersToWatch {
		if _, err := inf.AddEventHandler(handler); err != nil {
			return err
		}
	}
	s.factory.Start(ctx.Done())
	synced := s.factory.WaitForCacheSync(ctx.Done())
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, ok := range synced {
		if !ok {
			return errors.New("netpolicy: informer cache did not sync")
		}
	}
	s.started = true
	s.notify()
	return nil
}

// Events reports that List may have changed.
func (s *InformerSource) Events() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.events
}

// List reads the informer caches.
func (s *InformerSource) List(context.Context) (World, error) {
	if s == nil || s.factory == nil {
		return World{}, errors.New("netpolicy: informer source is not started")
	}
	everything := labels.Everything()
	pods, err := s.factory.Core().V1().Pods().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	namespaces, err := s.factory.Core().V1().Namespaces().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	services, err := s.factory.Core().V1().Services().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	nodes, err := s.factory.Core().V1().Nodes().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	policies, err := s.factory.Networking().V1().NetworkPolicies().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	slices, err := s.factory.Discovery().V1().EndpointSlices().Lister().List(everything)
	if err != nil {
		return World{}, err
	}
	return World{
		Pods:            pods,
		Namespaces:      namespaces,
		Services:        services,
		Nodes:           nodes,
		NetworkPolicies: policies,
		EndpointSlices:  slices,
	}, nil
}

func (s *InformerSource) notify() {
	if s == nil {
		return
	}
	select {
	case s.events <- struct{}{}:
	default:
	}
}

var (
	_ SnapshotSource = (*Compiler)(nil)
	_ Source         = (*InformerSource)(nil)
)
