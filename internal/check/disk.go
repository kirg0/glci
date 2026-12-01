package check

import (
	"context"
	"fmt"
	"math"
)

const diskFreePrefix = "disk:free:"

const minFreeDisk uint64 = 5 << 30

func diskKey(dir string) ResourceKey {
	return ResourceKey(diskFreePrefix + dir)
}

func diskResources(e *Env) []ResourceKey {
	if e.opts.Root == "" {
		return nil
	}

	return []ResourceKey{diskKey(e.opts.Root)}
}

func runEnvDisk(ctx context.Context, e *Env) Result {
	dir := e.opts.Root
	switch {
	case dir == "":
		return notApplicable("the project directory is not known in this run")
	case e.opts.FreeSpace == nil:
		return failed("no disk space probe is configured for checks", "")
	}

	free, err := fetch(ctx, e, diskKey(dir), func(context.Context) (uint64, error) { return e.opts.FreeSpace(dir) })
	if err != nil {
		return failed("free space on the volume of "+dir+" could not be measured: "+err.Error(), "")
	}
	if free < minFreeDisk {
		return failed(fmt.Sprintf("%s free on the volume of %s, under the %s glci asks for", gib(free), dir, gib(minFreeDisk)),
			fmt.Sprintf("Images, artifacts and the job cache of local runs take room on this volume. Free: %d bytes, wanted: %d bytes.", free, minFreeDisk))
	}

	return passed(gib(free) + " free on the volume of " + dir)
}

func gib(n uint64) string {
	return fmt.Sprintf("%.1f GiB", math.Floor(float64(n)/(1<<30)*10)/10)
}
