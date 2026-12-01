package check

import "context"

func RunImgPresent(ctx context.Context, e *Env) Result { return runImgPresent(ctx, e) }

func RunImgPlatform(ctx context.Context, e *Env) Result { return runImgPlatform(ctx, e) }

func RunRegAuth(ctx context.Context, e *Env) Result { return runRegAuth(ctx, e) }

func RunRegRatelimit(ctx context.Context, e *Env) Result { return runRegRatelimit(ctx, e) }

func ImagePresentResources(e *Env) []ResourceKey { return imagePresentResources(e) }

func ImagePlatformResources(e *Env) []ResourceKey { return imagePlatformResources(e) }

func RegAuthResources(e *Env) []ResourceKey { return regAuthResources(e) }

func RegRatelimitResources(e *Env) []ResourceKey { return regRatelimitResources(e) }

func RunSvcImages(ctx context.Context, e *Env) Result { return runSvcImages(ctx, e) }

func ServiceImagesResources(e *Env) []ResourceKey { return serviceImagesResources(e) }

func RunSvcReady(ctx context.Context, e *Env) Result { return runSvcReady(ctx, e) }

func ServiceReadyResources(e *Env) []ResourceKey { return serviceReadyResources(e) }
