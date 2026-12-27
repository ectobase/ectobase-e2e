// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Core and the providers publish the images of each commit of their main, with the reference that Nix
// gives them: PublishedImages<name>:<revision>. The charts name the same one. So an image is pulled if
// exactly its reference is published, and comes from Nix if not, whatever the pin or the override is.
const (
	// PublishedImages is where the images of core and the providers are.
	PublishedImages = "ghcr.io/ectobase/"
	// BuildImagesEnv=1 builds every image and pulls none.
	BuildImagesEnv = "E2E_BUILD_IMAGES"
)

// skopeo's limits, for a registry that does not answer: to look for an image, and to pull one.
const (
	lookTimeout = 30 * time.Second
	pullTimeout = 5 * time.Minute
)

// whyNix says why the image comes from Nix, and the registry is not even asked; "" if it is.
func whyNix(img NixImage) string {
	switch {
	case !strings.HasPrefix(img.Ref, PublishedImages):
		return "only this repository has it"
	case os.Getenv(BuildImagesEnv) == "1":
		return BuildImagesEnv + "=1"
	case strings.HasSuffix(img.Ref, "-dirty"):
		return "its checkout has changes"
	case exists(img.Path):
		return "it was built before"
	}
	return ""
}

// findPublished returns the references, by flake output, of the images that look finds in the
// registry. It logs a line for each of the others, which Nix builds. No failure of the registry is an
// error.
func findPublished(ctx context.Context, images map[string]NixImage, look func(context.Context, string) error) map[string]string {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found = map[string]string{}
	)
	for attr, img := range images {
		wg.Go(func() {
			why := whyNix(img)
			if why == "" {
				if err := look(ctx, img.Ref); err != nil {
					why = reason(err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if why == "" {
				found[attr] = img.Ref
			} else {
				log.Printf("images: %s from Nix: %s", img.Ref, why)
			}
		})
	}
	wg.Wait()
	return found
}

// lookFor fails unless the registry has the image ref and lets us read it.
func lookFor(ctx context.Context, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	_, err := Run(ctx, "skopeo", "inspect", "--raw", "docker://"+ref)
	return err
}

// pull copies the published image ref into an archive in dir, with ref as its name in the nodes.
func pull(ctx context.Context, ref, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	archive := filepath.Join(dir, "pulled.tar")
	_, err := Run(ctx, "skopeo", "--insecure-policy", "copy", "--quiet", "--retry-times", "2", "docker://"+ref, "docker-archive:"+archive+":"+ref)
	if err != nil {
		_ = os.Remove(archive)
	}
	return archive, err
}

// reason is the end of what a failed command wrote, such as "manifest unknown".
func reason(err error) string {
	s := strings.TrimSpace(Stderr(err))
	if s == "" {
		s = err.Error()
	}
	return strings.TrimSpace(s[strings.LastIndex(s, ": ")+1:])
}
