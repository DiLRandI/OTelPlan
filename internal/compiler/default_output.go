package compiler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const targetQueryVendorMode = "vendor"

// ErrDuplicateBuildOutputName identifies distinct commands that resolve to the same output name.
var ErrDuplicateBuildOutputName = errors.New("multiple build packages would write the same executable")

var (
	errCommandWithoutSources        = errors.New("command has no source files")
	errUnsupportedTargetQueryFlag   = errors.New("unsupported target query flag")
	errTargetQueryFlagValueRequired = errors.New("target query flag requires a value")
	errInvalidTargetQueryModuleMode = errors.New("unsupported target query module mode")
	errSingleFileBuildTargets       = errors.New("single-file build output requires exactly one package")
	errDirectoryBuildWithoutMain    = errors.New("directory build output requires a main package")
)

type buildTargetInfo struct {
	Name       string   `json:"Name"`
	ImportPath string   `json:"ImportPath"`
	GoFiles    []string `json:"GoFiles"`
	CgoFiles   []string `json:"CgoFiles"`
}

func defaultBuildOutput(ctx context.Context, dir string, env, flags, targets []string,
	goos, moduleMode string) (string, error) {
	data, err := queryBuildTargets(ctx, dir, env, flags, targets, moduleMode)
	if err != nil {
		return "", err
	}

	return decodeDefaultBuildOutput(data, goos)
}

func queryBuildTargets(ctx context.Context, dir string, env, flags, targets []string,
	moduleMode string) ([]byte, error) {
	err := validateTargetQueryFlags(flags, moduleMode)
	if err != nil {
		return nil, err
	}

	command := exec.CommandContext(ctx, "go", "list", "-json")
	command.Args = append(command.Args, "-mod="+moduleMode)
	command.Args = append(command.Args, flags...)
	command.Args = append(command.Args, "--")
	command.Args = append(command.Args, targets...)
	command.Dir, command.Env = dir, env

	data, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("read build targets: %w", err)
	}

	return data, nil
}

func validateTargetQueryFlags(flags []string, moduleMode string) error {
	switch moduleMode {
	case "readonly", "mod", targetQueryVendorMode:
	default:
		return errInvalidTargetQueryModuleMode
	}

	for position := 0; position < len(flags); position++ {
		if !strings.HasPrefix(flags[position], "-") {
			return errUnsupportedTargetQueryFlag
		}

		name, value, hasValue := strings.Cut(flags[position], "=")
		name = strings.TrimPrefix(name, "-")

		name = "-" + strings.TrimPrefix(name, "-")
		if name == buildTagsFlag && !hasValue {
			position++
			if position >= len(flags) {
				return errTargetQueryFlagValueRequired
			}

			continue
		}

		err := validateTargetQueryFlag(name, value, hasValue)
		if err != nil {
			return err
		}
	}

	return nil
}

func validateTargetQueryFlag(name, value string, hasValue bool) error {
	switch name {
	case buildTagsFlag:
		return nil
	case "-buildvcs":
		if hasValue && value == "auto" {
			return nil
		}
	case "-race", "-msan", "-asan", "-trimpath":
	default:
		return errUnsupportedTargetQueryFlag
	}

	err := validateBooleanBuildFlag(value, hasValue)
	if err != nil {
		return fmt.Errorf("target query flag %s: %w", name, err)
	}

	return nil
}

func decodeDefaultBuildOutput(data []byte, goos string) (string, error) {
	packages, err := decodeBuildTargets(data)
	if err != nil {
		return "", err
	}

	name := ""

	for _, pkg := range packages {
		if pkg.Name != "main" {
			continue
		}

		name, err = executableTargetName(pkg)
		if err != nil {
			return "", err
		}
	}

	if len(packages) != 1 || name == "" {
		return "", nil
	}

	if goos == "windows" {
		name += ".exe"
	}

	return name, nil
}

func decodeBuildTargets(data []byte) ([]buildTargetInfo, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))

	var packages []buildTargetInfo

	for {
		var pkg buildTargetInfo

		err := decoder.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			return packages, nil
		}

		if err != nil {
			return nil, fmt.Errorf("decode build targets: %w", err)
		}

		packages = append(packages, pkg)
	}
}

func decodeExplicitBuildOutputs(data []byte, goos string, directory bool) ([]string, error) {
	packages, err := decodeBuildTargets(data)
	if err != nil {
		return nil, err
	}

	if !directory {
		if len(packages) != 1 {
			return nil, errSingleFileBuildTargets
		}

		return []string{""}, nil
	}

	return directoryBuildOutputNames(packages, goos)
}

func directoryBuildOutputNames(packages []buildTargetInfo, goos string) ([]string, error) {
	owners := make(map[string]string, len(packages))
	for _, pkg := range packages {
		if pkg.Name != "main" {
			continue
		}

		name, nameErr := executableTargetName(pkg)
		if nameErr != nil {
			return nil, nameErr
		}

		if goos == "windows" {
			name += ".exe"
		}

		if owner, exists := owners[name]; exists && owner != pkg.ImportPath {
			return nil, fmt.Errorf("%w %q", ErrDuplicateBuildOutputName, name)
		}

		owners[name] = pkg.ImportPath
	}

	if len(owners) == 0 {
		return nil, errDirectoryBuildWithoutMain
	}

	return slices.Sorted(maps.Keys(owners)), nil
}

func executableTargetName(pkg buildTargetInfo) (string, error) {
	if pkg.ImportPath == "command-line-arguments" {
		switch {
		case len(pkg.GoFiles) > 0:
			return strings.TrimSuffix(filepath.Base(pkg.GoFiles[0]), ".go"), nil
		case len(pkg.CgoFiles) > 0:
			return strings.TrimSuffix(filepath.Base(pkg.CgoFiles[0]), ".go"), nil
		default:
			return "", errCommandWithoutSources
		}
	}

	directory, name := path.Split(pkg.ImportPath)
	if directory != "" && isBuildVersionElement(name) {
		return path.Base(directory), nil
	}

	return name, nil
}

// Go strips a final version element such as v2 or v10 when naming an executable.
func isBuildVersionElement(name string) bool {
	major, ok := strings.CutPrefix(name, "v")
	if !ok || major == "" || major[0] == '0' || major == "1" {
		return false
	}

	for _, digit := range major {
		if digit < '0' || digit > '9' {
			return false
		}
	}

	return true
}
