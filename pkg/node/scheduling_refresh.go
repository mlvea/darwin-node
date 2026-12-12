package node

import (
	"context"
	"strings"
)

// refreshScheduling reads the injectable host probes (darwin sysctls and
// statfs by default) onto the inventory Apply publishes.
func (p *StatusProvider) refreshScheduling(ctx context.Context) {
	if p == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	memFn := p.MemoryLevel
	diskFn := p.CacheDiskUsed
	brandFn := p.CPUBrand
	verFn := p.MacOSVersion
	cacheDir := p.CacheDir
	p.mu.Unlock()

	if memFn == nil {
		memFn = func(context.Context) (int, error) { return readVMPressureLevel() }
	}
	memSet := false
	memLevel := 0
	if lvl, err := memFn(ctx); err == nil {
		memSet = true
		memLevel = lvl
	}

	cacheSet := false
	cacheUsed := 0.0
	if strings.TrimSpace(cacheDir) != "" {
		if diskFn == nil {
			diskFn = func(_ context.Context, path string) (float64, error) {
				return statfsUsedFraction(path)
			}
		}
		if used, err := diskFn(ctx, cacheDir); err == nil {
			cacheSet = true
			cacheUsed = used
		}
	}

	if brandFn == nil {
		brandFn = func(context.Context) (string, error) { return readCPUBrand() }
	}
	brand := ""
	if s, err := brandFn(ctx); err == nil {
		brand = strings.TrimSpace(s)
	}
	if verFn == nil {
		verFn = func(context.Context) (string, error) { return readProductVersion() }
	}
	product := ""
	if s, err := verFn(ctx); err == nil {
		product = strings.TrimSpace(s)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.inv.MemLevelSet = memSet
	p.inv.MemLevel = memLevel
	p.inv.CacheUsedSet = cacheSet
	p.inv.CacheUsed = cacheUsed
	if brand != "" {
		p.inv.ShapeBrand = brand
	}
	if product != "" {
		p.inv.ShapeProductVersion = product
	}
	if strings.TrimSpace(cacheDir) != "" {
		p.inv.CacheRoot = cacheDir
	}
}
