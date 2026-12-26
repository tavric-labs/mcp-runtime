package server

// This file implements the "server build" command for building Docker images.
// It handles Docker image building, metadata file updates, and registry integration.
//
// Example usage:
//   mcp-runtime server build image my-server --tag v1.0.0
//   mcp-runtime server build image my-server --dockerfile custom.Dockerfile --registry my-registry.com

import (
	"context"
	"errors"
	"fmt"
	"mcp-runtime/pkg/topology"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"mcp-runtime/internal/blueprint"
	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
	"mcp-runtime/internal/cli/registry"
	"mcp-runtime/internal/cli/registry/ref"
	"mcp-runtime/internal/cli/registry/resolve"
)

const buildTenantScopeTimeout = 30 * time.Second
const defaultDockerBuildPlatform = "linux/amd64"

// yamlMarshal is a test seam for yaml.Marshal.
var yamlMarshal = yaml.Marshal

func buildImage(ctx context.Context, logger *zap.Logger, serverName, dockerfile, metadataFile, metadataDir, registryURL, tag, platform, contextDir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Get registry URL. Use the same resolution as `server push` (saved
	// platform login first, then env/cluster discovery) so the tag written
	// here is the ref the user pushes and deploys. Without it a laptop user
	// with no MCP_* env and no kubeconfig got the in-cluster registry DNS name.
	resolvedRegistry := registryURL == ""
	if resolvedRegistry {
		registryURL = registry.ResolvePlatformRegistryURL(logger)
	}

	// Get tag
	if tag == "" {
		tag = resolve.GitTag(func(name string, args []string) (resolve.OutputCommand, error) {
			return core.ExecCommandWithValidators(name, args)
		})
	}

	logger.Info("Building image", zap.String("server", serverName))

	// Determine image name
	repository, err := scopedRepositoryNameForBuild(ctx, serverName, metadataFile, metadataDir)
	if err != nil {
		core.Error("Failed to resolve image repository")
		core.LogStructuredError(logger, err, "Failed to resolve image repository")
		return err
	}
	imageName := fmt.Sprintf("%s/%s", registryURL, repository)
	fullImage := fmt.Sprintf("%s:%s", imageName, tag)
	platform = normalizeDockerBuildPlatform(platform)
	core.Info("Image repository: " + imageName)
	if resolvedRegistry {
		warnIfInClusterRegistryWithoutLogin(registryURL)
	}

	// Build Docker image
	buildArgs := []string{"build"}
	if platform != "" {
		buildArgs = append(buildArgs, "--platform", platform)
	}
	buildArgs = append(buildArgs, "-f", dockerfile, "-t", fullImage, contextDir)
	// #nosec G204 -- command arguments are built from trusted inputs and fixed verbs.
	buildCmd, err := core.ExecCommandWithValidators("docker", buildArgs)
	if err != nil {
		return err
	}
	buildCmd.SetStdout(os.Stdout)
	buildCmd.SetStderr(os.Stderr)

	if err := maybeCachedBuild(ctx, fullImage, dockerfile, contextDir, platform, buildCmd.Run); err != nil {
		wrappedErr := core.WrapWithBaseAndContext(
			core.ErrBuildImageFailed,
			err,
			fmt.Sprintf("failed to build image for %s: %v", serverName, err),
			map[string]any{"server": serverName, "image": fullImage, "dockerfile": dockerfile, "component": "build"},
		)
		core.Error("Failed to build image")
		core.Info(fmt.Sprintf("Check that Docker is running and that the Dockerfile %q and build context %q exist (see --dockerfile and --context).", dockerfile, contextDir))
		core.LogStructuredError(logger, wrappedErr, "Failed to build image")
		return wrappedErr
	}

	logger.Info("Image built successfully", zap.String("image", fullImage))

	// Update metadata file (required for a successful build: CI and scripts rely on non-zero exit)
	if err := updateMetadataImage(serverName, imageName, tag, metadataFile, metadataDir); err != nil {
		core.LogStructuredError(logger, err, "Image built but metadata update failed")
		return err
	}

	core.Success(fmt.Sprintf("Built image %s", fullImage))
	pushHint := fmt.Sprintf("mcp-runtime server push --image %s", fullImage)
	if scope, ok := metadataScopeForBuild(serverName, metadataFile, metadataDir); ok {
		pushHint += " --scope " + scope
	}
	core.Info("Push it with: " + pushHint)

	return nil
}

// warnIfInClusterRegistryWithoutLogin explains an image tag that only resolves
// inside a cluster because there is no saved sign-in.
func warnIfInClusterRegistryWithoutLogin(registryURL string) {
	host, _, _ := strings.Cut(registryURL, "/")
	host, _, _ = strings.Cut(host, ":")
	if !strings.HasSuffix(host, ".svc.cluster.local") {
		return
	}
	if _, _, _, err := authfile.ResolveToken(); !errors.Is(err, authfile.ErrNotFound) {
		return
	}
	core.Warn("Not logged in: tagging for the in-cluster registry. Sign in with mcp-runtime auth login --api-url <platform-url> and rebuild to target your platform registry.")
}

func metadataScopeForBuild(serverName, metadataFile, metadataDir string) (string, bool) {
	server, ok, err := findMetadataServer(serverName, metadataFile, metadataDir)
	if err != nil || !ok {
		return "", false
	}
	scope, err := topology.NormalizeScope(string(server.Scope))
	if err != nil || scope == "" {
		return "", false
	}
	return string(scope), true
}

func scopedRepositoryNameForBuild(ctx context.Context, serverName, metadataFile, metadataDir string) (string, error) {
	server, ok, err := findMetadataServer(serverName, metadataFile, metadataDir)
	if err != nil {
		return "", core.WrapWithBase(core.ErrLoadMetadataFailed, err, fmt.Sprintf("failed to load metadata: %v", err))
	}
	if !ok {
		return serverName, nil
	}
	scope, err := topology.NormalizeScope(string(server.Scope))
	if err != nil {
		return serverName, nil
	}
	if scope == topology.ScopeTenant {
		repository := serverName
		if image := strings.TrimSpace(server.Image); image != "" {
			imageRepository, _ := ref.SplitImage(image)
			imageRepository = ref.DropRegistryPrefix(imageRepository)
			if strings.Contains(imageRepository, "/") {
				repository = imageRepository
			}
		}
		client, err := platformapi.NewPlatformClient()
		if err != nil {
			return "", fmt.Errorf("build tenant-scoped image requires platform credentials. Run `mcp-runtime auth login --api-url <platform-url>`, or set MCP_PLATFORM_API_TOKEN with a saved or explicit MCP_PLATFORM_API_URL: %w", err)
		}
		scopedCtx, cancel := context.WithTimeout(ctx, buildTenantScopeTimeout)
		defer cancel()
		return registry.ScopedRegistryRepository(scopedCtx, client, repository, scope)
	}
	return registry.ScopedRegistryRepository(ctx, nil, serverName, scope)
}

func findMetadataServer(serverName, metadataFile, metadataDir string) (blueprint.ServerMetadata, bool, error) {
	files := []string{}
	if metadataFile != "" {
		files = append(files, metadataFile)
	} else {
		yamlFiles, _ := filepath.Glob(filepath.Join(metadataDir, "*.yaml"))
		ymlFiles, _ := filepath.Glob(filepath.Join(metadataDir, "*.yml"))
		files = append(files, yamlFiles...)
		files = append(files, ymlFiles...)
	}

	for _, file := range files {
		registry, err := blueprint.LoadFromFile(file)
		if err != nil {
			if metadataFile != "" {
				return blueprint.ServerMetadata{}, false, err
			}
			continue
		}
		for _, server := range registry.Servers {
			if server.Name == serverName {
				return server, true, nil
			}
		}
	}
	return blueprint.ServerMetadata{}, false, nil
}

// BuildImage builds a Docker image and updates MCP metadata for the server.
func BuildImage(ctx context.Context, logger *zap.Logger, serverName, dockerfile, metadataFile, metadataDir, registryURL, tag, platform, contextDir string) error {
	return buildImage(ctx, logger, serverName, dockerfile, metadataFile, metadataDir, registryURL, tag, platform, contextDir)
}

func normalizeDockerBuildPlatform(platform string) string {
	if platform = strings.TrimSpace(platform); platform != "" {
		return platform
	}
	if platform = strings.TrimSpace(os.Getenv("MCP_DOCKER_PLATFORM")); platform != "" {
		return platform
	}
	return defaultDockerBuildPlatform
}

// missingServerDetail explains why no metadata file matched serverName: it
// names the directory searched and the servers that directory does list, so a
// mistyped name is obvious and an empty directory points at `server init`.
func missingServerDetail(serverName, metadataDir string) string {
	files, _ := filepath.Glob(filepath.Join(metadataDir, "*.yaml"))
	ymlFiles, _ := filepath.Glob(filepath.Join(metadataDir, "*.yml"))
	files = append(files, ymlFiles...)
	var known []string
	for _, file := range files {
		registry, err := blueprint.LoadFromFile(file)
		if err != nil {
			continue
		}
		for _, s := range registry.Servers {
			known = append(known, s.Name)
		}
	}
	if len(known) == 0 {
		return fmt.Sprintf("no servers are defined in %s; run `mcp-runtime server init %s` first", metadataDir, serverName)
	}
	return fmt.Sprintf("%s lists %s, not %s; check the name or run `mcp-runtime server init %s`", metadataDir, strings.Join(known, ", "), serverName, serverName)
}

// missingServerInFileDetail names the servers an explicit metadata file lists
// when it does not contain serverName.
func missingServerInFileDetail(serverName, file string) string {
	registry, err := blueprint.LoadFromFile(file)
	if err != nil || len(registry.Servers) == 0 {
		return fmt.Sprintf("%s defines no servers; run `mcp-runtime server init %s` first", file, serverName)
	}
	known := make([]string, 0, len(registry.Servers))
	for _, s := range registry.Servers {
		known = append(known, s.Name)
	}
	return fmt.Sprintf("%s lists %s, not %s; check the name or run `mcp-runtime server init %s`", file, strings.Join(known, ", "), serverName, serverName)
}

func updateMetadataImage(serverName, imageName, tag, metadataFile, metadataDir string) error {
	// Find the metadata file containing this server
	var targetFile string

	if metadataFile != "" {
		targetFile = metadataFile
	} else {
		// Search in metadata directory
		files, _ := filepath.Glob(filepath.Join(metadataDir, "*.yaml"))
		ymlFiles, _ := filepath.Glob(filepath.Join(metadataDir, "*.yml"))
		files = append(files, ymlFiles...)

		for _, file := range files {
			registry, err := blueprint.LoadFromFile(file)
			if err != nil {
				continue
			}
			for _, s := range registry.Servers {
				if s.Name == serverName {
					targetFile = file
					break
				}
			}
			if targetFile != "" {
				break
			}
		}
	}

	if targetFile == "" {
		detail := missingServerDetail(serverName, metadataDir)
		err := core.NewWithBase(core.ErrMetadataFileNotFound, fmt.Sprintf("metadata file not found for server %s: %s", serverName, detail))
		core.Error("Metadata file not found: " + detail)
		// Note: No logger available in this helper function
		return err
	}

	// Load and update the entries as written, without persisting loader defaults.
	registry, err := loadMetadataForRewrite(targetFile)
	if err != nil {
		wrappedErr := core.WrapWithBase(core.ErrLoadMetadataFailed, err, fmt.Sprintf("failed to load metadata: %v", err))
		core.Error(fmt.Sprintf("Failed to load metadata %s: %v", targetFile, err))
		// Note: No logger available in this helper function
		return wrappedErr
	}

	// Update server image
	updated := false
	for i := range registry.Servers {
		if registry.Servers[i].Name == serverName {
			registry.Servers[i].Image = imageName
			registry.Servers[i].ImageTag = tag
			updated = true
			break
		}
	}

	if !updated {
		detail := missingServerInFileDetail(serverName, targetFile)
		err := core.NewWithBase(core.ErrServerNotFoundInMetadata, fmt.Sprintf("server %s not found in metadata: %s", serverName, detail))
		core.Error("Server not found in metadata: " + detail)
		// Note: No logger available in this helper function
		return err
	}

	// Write back
	data, err := yamlMarshal(registry)
	if err != nil {
		wrappedErr := core.WrapWithBase(core.ErrMarshalMetadataFailed, err, fmt.Sprintf("failed to marshal metadata: %v", err))
		core.Error("Failed to marshal metadata")
		// Note: No logger available in this helper function
		return wrappedErr
	}

	fileMode := os.FileMode(0o600)
	if info, statErr := os.Stat(targetFile); statErr == nil {
		fileMode = info.Mode().Perm()
		if fileMode&0o200 == 0 {
			writeErr := fmt.Errorf("file is not writable: %s", targetFile)
			wrappedErr := core.WrapWithBase(core.ErrWriteMetadataFailed, writeErr, fmt.Sprintf("failed to write metadata: %v", writeErr))
			core.Error("Failed to write metadata")
			// Note: No logger available in this helper function
			return wrappedErr
		}
	}

	if err := os.WriteFile(targetFile, data, fileMode); err != nil {
		wrappedErr := core.WrapWithBase(core.ErrWriteMetadataFailed, err, fmt.Sprintf("failed to write metadata: %v", err))
		core.Error("Failed to write metadata")
		// Note: No logger available in this helper function
		return wrappedErr
	}

	return nil
}
