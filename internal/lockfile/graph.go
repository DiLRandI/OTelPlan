package lockfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/DiLRandI/OTelPlan/internal/model"
	"golang.org/x/mod/modfile"
)

const localReplacement = "local"

type graphModule struct {
	Path               string   `json:"path"`
	Version            string   `json:"version"`
	Main               bool     `json:"main"`
	Replacement        string   `json:"replacement,omitempty"`
	ReplacementVersion string   `json:"replacementVersion,omitempty"`
	Manifest           []string `json:"manifest,omitempty"`
	Sums               []string `json:"sums,omitempty"`
	Vendor             []string `json:"vendor,omitempty"`
}

type graphBuildEnvironment struct {
	GoVersion     string   `json:"goVersion"`
	GOOS          string   `json:"goos"`
	GOARCH        string   `json:"goarch"`
	BuildTags     []string `json:"buildTags,omitempty"`
	ModuleMode    string   `json:"moduleMode,omitempty"`
	Workspace     bool     `json:"workspace"`
	CGOEnabled    string   `json:"cgoEnabled,omitempty"`
	GOEXPERIMENT  string   `json:"goexperiment,omitempty"`
	GOFIPS140     string   `json:"gofips140,omitempty"`
	GOAMD64       string   `json:"goamd64,omitempty"`
	GOARM         string   `json:"goarm,omitempty"`
	GOARM64       string   `json:"goarm64,omitempty"`
	GO386         string   `json:"go386,omitempty"`
	GOMIPS        string   `json:"gomips,omitempty"`
	GOMIPS64      string   `json:"gomips64,omitempty"`
	GOPPC64       string   `json:"goppc64,omitempty"`
	GORISCV64     string   `json:"goriscv64,omitempty"`
	GOWASM        string   `json:"gowasm,omitempty"`
	CGOCFLAGS     string   `json:"cgoCFlags,omitempty"`
	CGOCPPFLAGS   string   `json:"cgoCPPFlags,omitempty"`
	CGOLDFLAGS    string   `json:"cgoLDFlags,omitempty"`
	CGOFFLAGS     string   `json:"cgoFFlags,omitempty"`
	CC            string   `json:"cc,omitempty"`
	CXX           string   `json:"cxx,omitempty"`
	CGOCXXFLAGS   string   `json:"cgoCXXFlags,omitempty"`
	SemanticFlags []string `json:"semanticFlags,omitempty"`
	ModFile       []string `json:"modFile,omitempty"`
	ModFileSums   []string `json:"modFileSums,omitempty"`
}

// GraphDigest hashes module metadata and effective build inputs, normalizing local
// module and workspace paths. It reads manifests and checksums without modifying them.
func GraphDigest(code *model.CodeModel) (string, error) {
	if code == nil || len(code.Modules) == 0 {
		return "", errMissingModuleMetadata
	}

	effectiveBuild, err := graphEnvironment(code)
	if err != nil {
		return "", err
	}

	snapshot := struct {
		GOOS            string                `json:"goos"`
		GOARCH          string                `json:"goarch"`
		Tags            []string              `json:"tags"`
		Modules         []graphModule         `json:"modules"`
		Workspace       []string              `json:"workspace,omitempty"`
		WorkspaceSums   []string              `json:"workspaceSums,omitempty"`
		WorkspaceVendor []string              `json:"workspaceVendor,omitempty"`
		EffectiveBuild  graphBuildEnvironment `json:"effectiveBuild"`
	}{
		GOOS: code.GOOS, GOARCH: code.GOARCH, Tags: append([]string{}, code.BuildTags...),
		Modules: nil, Workspace: nil, WorkspaceSums: nil, WorkspaceVendor: nil,
		EffectiveBuild: effectiveBuild,
	}

	sort.Strings(snapshot.Tags)

	for _, module := range code.Modules {
		entry, err := fingerprintModule(module, code.EffectiveBuild.ModFile)
		if err != nil {
			return "", err
		}

		snapshot.Modules = append(snapshot.Modules, entry)
	}

	sort.Slice(snapshot.Modules, func(i, j int) bool { return snapshot.Modules[i].Path < snapshot.Modules[j].Path })

	workspace, err := fingerprintWorkspace(code.WorkspaceFile)
	if err != nil {
		return "", err
	}

	snapshot.Workspace = workspace.Manifest
	snapshot.WorkspaceSums = workspace.Sums
	snapshot.WorkspaceVendor = workspace.Vendor

	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", fmt.Errorf("encode module graph: %w", err)
	}

	return Digest(data), nil
}

func companionSum(modfile string) string {
	if before, ok := strings.CutSuffix(modfile, ".mod"); ok {
		return before + ".sum"
	}

	return modfile + ".sum"
}

func moduleManifest(filename string) ([]string, error) {
	data, err := readGraphInput(filename)
	if err != nil {
		return nil, fmt.Errorf("read module manifest: %w", err)
	}

	parsed, err := modfile.Parse(filename, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse module manifest: %w", err)
	}

	normalizeReplacements(parsed.Replace)

	return manifestLines(parsed.Syntax, parsed.Godebug), nil
}

func normalizeReplacements(replacements []*modfile.Replace) {
	for _, replacement := range replacements {
		if replacement.New.Version != "" {
			continue
		}

		for i, token := range replacement.Syntax.Token {
			if token == "=>" && i+1 < len(replacement.Syntax.Token) {
				replacement.Syntax.Token[i+1] = localReplacement

				break
			}
		}
	}
}

func manifestLines(syntax *modfile.FileSyntax, godebug []*modfile.Godebug) []string {
	shadowed := shadowedGodebugLines(godebug)

	var lines []string

	for _, statement := range syntax.Stmt {
		switch node := statement.(type) {
		case *modfile.Line:
			if !shadowed[node] {
				lines = append(lines, strings.Join(node.Token, " "))
			}
		case *modfile.LineBlock:
			for _, line := range node.Line {
				if !shadowed[line] {
					lines = append(lines, strings.Join(node.Token, " ")+" "+strings.Join(line.Token, " "))
				}
			}
		}
	}

	sort.Strings(lines)

	return lines
}

// Go uses the last godebug directive for each key. Discard earlier values before sorting.
func shadowedGodebugLines(settings []*modfile.Godebug) map[*modfile.Line]bool {
	if len(settings) <= 1 {
		return nil
	}

	last := make(map[string]*modfile.Line, len(settings))
	shadowed := make(map[*modfile.Line]bool)

	for _, setting := range settings {
		if previous := last[setting.Key]; previous != nil {
			shadowed[previous] = true
		}

		last[setting.Key] = setting.Syntax
	}

	return shadowed
}

func optionalLines(filename string) ([]string, error) {
	data, err := readGraphInput(filename)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read module graph input: %w", err)
	}

	var lines []string

	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		for i, field := range fields {
			if field == "=>" && i+2 == len(fields) {
				fields[i+1] = localReplacement
			}
		}

		if len(fields) > 0 {
			lines = append(lines, strings.Join(fields, " "))
		}
	}

	sort.Strings(lines)

	return lines, nil
}

func graphEnvironment(code *model.CodeModel) (graphBuildEnvironment, error) {
	build := code.EffectiveBuild
	if build.GoVersion == "" {
		build.GoVersion = code.GoVersion
	}

	if build.GOOS == "" {
		build.GOOS = code.GOOS
	}

	if build.GOARCH == "" {
		build.GOARCH = code.GOARCH
	}

	if len(build.BuildTags) == 0 {
		build.BuildTags = append([]string(nil), code.BuildTags...)
	}

	if build.Workspace || code.WorkspaceFile != "" {
		build.Workspace = true
	}

	environment := graphBuildEnvironment{
		GoVersion: build.GoVersion, GOOS: build.GOOS, GOARCH: build.GOARCH,
		BuildTags: append([]string(nil), build.BuildTags...), ModuleMode: build.ModuleMode,
		Workspace: build.Workspace, CGOEnabled: build.CGOEnabled, GOEXPERIMENT: build.GOEXPERIMENT,
		GOFIPS140: build.GOFIPS140, GOAMD64: build.GOAMD64, GOARM: build.GOARM,
		GO386: build.GO386, GOARM64: build.GOARM64, GOMIPS: build.GOMIPS, GOMIPS64: build.GOMIPS64,
		GOPPC64: build.GOPPC64, GORISCV64: build.GORISCV64, GOWASM: build.GOWASM,
		CGOCFLAGS: build.CGOCFLAGS, CGOCPPFLAGS: build.CGOCPPFLAGS,
		CGOLDFLAGS: build.CGOLDFLAGS, CGOFFLAGS: build.CGOFFLAGS,
		SemanticFlags: append([]string(nil), build.SemanticFlags...),
		CC:            build.CC, CXX: build.CXX, CGOCXXFLAGS: build.CGOCXXFLAGS,
		ModFile: nil, ModFileSums: nil,
	}

	normalizeGraphArchitecture(&environment)

	err := normalizeGraphCGO(&environment, code.ModuleRoot)
	if err != nil {
		return environment, err
	}

	sort.Strings(environment.BuildTags)
	sort.Strings(environment.SemanticFlags)

	err = fingerprintAlternateManifest(&environment, build.ModFile)
	if err != nil {
		return environment, err
	}

	return environment, nil
}

func fingerprintAlternateManifest(environment *graphBuildEnvironment, filename string) error {
	if filename == "" {
		return nil
	}

	manifest, err := moduleManifest(filename)
	if err != nil {
		return err
	}

	environment.ModFile = manifest
	environment.ModFileSums, err = optionalLines(companionSum(filename))

	return err
}

func normalizeGraphArchitecture(effective *graphBuildEnvironment) {
	architecture := effective.GOARCH

	for _, setting := range []struct {
		active bool
		value  *string
	}{
		{active: architecture == "amd64", value: &effective.GOAMD64},
		{active: architecture == "arm", value: &effective.GOARM},
		{active: architecture == "arm64", value: &effective.GOARM64},
		{active: architecture == "386", value: &effective.GO386},
		{active: architecture == "mips" || architecture == "mipsle", value: &effective.GOMIPS},
		{active: architecture == "mips64" || architecture == "mips64le", value: &effective.GOMIPS64},
		{active: architecture == "ppc64" || architecture == "ppc64le", value: &effective.GOPPC64},
		{active: architecture == "riscv64", value: &effective.GORISCV64},
		{active: architecture == "wasm", value: &effective.GOWASM},
	} {
		if !setting.active {
			*setting.value = ""
		}
	}
}

func normalizeGraphCGO(effective *graphBuildEnvironment, root string) error {
	for _, value := range []*string{
		&effective.CC, &effective.CXX, &effective.CGOCFLAGS, &effective.CGOCPPFLAGS,
		&effective.CGOCXXFLAGS, &effective.CGOLDFLAGS, &effective.CGOFFLAGS,
	} {
		if effective.CGOEnabled == "0" {
			*value = ""

			continue
		}

		if strings.ContainsRune(*value, 0) || strings.ContainsRune(root, 0) {
			return errInvalidCGOEnvironment
		}

		if root != "" {
			*value = normalizeCGOPaths(*value, filepath.Clean(root))
		}
	}

	return nil
}

func fingerprintModule(module model.ModuleInfo, alternateManifest string) (graphModule, error) {
	entry := graphModule{
		Path: module.Path, Version: module.Version, Main: module.Main,
		Replacement: "", ReplacementVersion: "", Manifest: nil, Sums: nil, Vendor: nil,
	}
	local := module.Main

	dir := module.Dir

	if module.Replace != nil {
		entry.Replacement = module.Replace.Path

		entry.ReplacementVersion = module.Replace.Version

		if module.Replace.Version == "" {
			local = true
			dir = module.Replace.Dir
			entry.Replacement = localReplacement
		}
	}

	if !local {
		return entry, nil
	}

	if dir == "" {
		return entry, errMissingLocalModuleDirectory
	}

	manifestPath := filepath.Join(dir, "go.mod")
	if module.Main && alternateManifest != "" {
		manifestPath = alternateManifest
	}

	manifest, err := moduleManifest(manifestPath)
	if err != nil {
		return entry, err
	}

	entry.Manifest = manifest

	entry.Sums, err = optionalLines(companionSum(manifestPath))
	if err != nil {
		return entry, err
	}

	entry.Vendor, err = optionalLines(filepath.Join(dir, "vendor", "modules.txt"))
	if err != nil {
		return entry, err
	}

	return entry, nil
}

type graphWorkspace struct {
	Manifest []string
	Sums     []string
	Vendor   []string
}

func fingerprintWorkspace(filename string) (graphWorkspace, error) {
	var workspace graphWorkspace
	if filename == "" {
		return workspace, nil
	}

	data, err := readGraphInput(filename)
	if err != nil {
		return workspace, fmt.Errorf("read workspace manifest: %w", err)
	}

	work, err := modfile.ParseWork(filename, data, nil)
	if err != nil {
		return workspace, fmt.Errorf("parse workspace manifest: %w", err)
	}

	directory := filepath.Dir(filename)
	for _, use := range work.Use {
		err := normalizeWorkspaceUse(use, directory)
		if err != nil {
			return workspace, err
		}
	}

	normalizeReplacements(work.Replace)
	workspace.Manifest = manifestLines(work.Syntax, work.Godebug)

	workspace.Sums, err = optionalLines(filename + ".sum")
	if err != nil {
		return workspace, err
	}

	workspace.Vendor, err = optionalLines(filepath.Join(directory, "vendor", "modules.txt"))
	if err != nil {
		return workspace, err
	}

	return workspace, nil
}

func normalizeWorkspaceUse(use *modfile.Use, workspaceDirectory string) error {
	directory := use.Path
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(workspaceDirectory, directory)
	}

	data, err := readGraphInput(filepath.Join(directory, "go.mod"))
	if err != nil {
		return fmt.Errorf("read workspace module: %w", err)
	}

	module, err := modfile.Parse("go.mod", data, nil)
	if err != nil || module.Module == nil {
		return errInvalidWorkspaceModule
	}

	tokens := use.Syntax.Token
	tokens[len(tokens)-1] = module.Module.Mod.Path

	return nil
}
