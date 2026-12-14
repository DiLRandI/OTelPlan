# OTelC backend

OTelPlan pins `otelc v1.1.0`, source commit
`449ee08a682586adb177e4402845ed404565879f`. Other versions fail compatibility
validation. Compile/build require that executable on `PATH`, verify its reported
version, and compute a SHA-256 digest. Lock/validate use the configured identity
and known capabilities without running the executable.

Backend-specific rule syntax remains inside the adapter. User policies resolve
to exact backend-neutral plans. See [compiler architecture](ARCHITECTURE.md#build-isolation-and-publication).

## Build the pinned backend

From a separate checkout:

```sh
git clone --branch v1.1.0 --depth 1 \
  https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation.git
cd opentelemetry-go-compile-instrumentation
git rev-parse HEAD
# Verify 449ee08a682586adb177e4402845ed404565879f before building.
go build -mod=readonly -trimpath \
  -ldflags '-X go.opentelemetry.io/otelc/tool/util.Version=v1.1.0' \
  -o /absolute/output/path/otelc ./tool/cmd/otelc
```

Place the executable on `PATH`. `otelc version` must report v1.1.0.
The CI workflow uses the exact commit rather than a moving upstream branch.

## Support matrix

| Area | Current behavior |
| --- | --- |
| Toolchain | OTelPlan requires Go 1.27.5 or a later 1.27.x patch. The generated runtime module declares Go 1.26, the minimum for its pinned OpenTelemetry Go 1.47.0 dependencies. |
| Platforms | Linux is the supported platform, covered by CI and real backend E2E. |
| Selection | Exact importable-package functions and value/pointer receiver methods with Go bodies. |
| Context | A non-nil unique `context.Context` argument is replaced with the child context. Nil arguments stay nil and skip instrumentation. Explicit root strategies are supported. |
| Errors | Configured returned-error indexes are recorded with a bounded status description. Return values remain unchanged. |
| Attributes | Explicit constants, static symbol metadata, and typed scalar argument/result field paths, including private/imported named types. |
| Generics | Explicit root spans, returned errors, and captures through concrete types. Generic context replacement and unbound capture types are rejected. Some generic receiver methods fail under the pin. |
| Variadics | Built-in element types supported through typed hooks. Application-defined element types rejected. |
| `package main` | Instrumentation targets rejected pending verified command-specific build scoping. Building a command that calls instrumented library packages is supported. |
| Panics | Deferred after hooks end spans and preserve panic propagation. Panic values are not observable. |
| Modules/workspaces | Isolated copies preserve dependency-selection validation, local replacements, and explicit source-selection flags. |
| Vendor mode | Isolated combined workspace vendoring with content verification; dependency preparation required for offline use. |

## Exact rules and runtime hooks

`RenderRules` emits deterministic function-entry rules and stable hook bindings.
It preserves receiver identity, rejects duplicate/inconsistent targets, and
prevents instrumentation of generated hook packages. The capability map follows
the pinned [hook API](https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation/blob/v1.1.0/pkg/hook/context.go)
and [trampoline implementation](https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation/blob/v1.1.0/tool/internal/instrument/trampoline.go).
Backend argument indexes include receivers; policy indexes exclude them.

Each invocation owns its span state. Before hooks inherit a non-nil selected
parent context and replace the application context argument. Nil argument-context
invocations skip instrumentation, leave the argument nil, and do not run attribute
accessors. Policy `context.mode: root` permits a root only when no context argument
is available; it does not force a root for declarations that already accept
context. After hooks record configured errors and end each started span exactly once.

The instrumentation scope is `otelplan.io/business` with the supplied runtime
version. Generated hooks install no SDK or exporter. The application must
configure its normal OpenTelemetry provider/exporter for recording spans.

## Attribute capture

Argument/constant/symbol attributes bind at entry; result and error-type
attributes bind at exit.
Explicit symbol fields compile to string literals without application reads or
method calls. Their source selector remains backend-independent; see
[policy metadata fields](POLICY.md#symbol-metadata-attributes).
Extraction is guarded by `span.IsRecording()`. Typed package-local helpers avoid
importing application packages into the generated runtime and avoid triggering
otherwise unused package initializers. Explicit `errorType` accessors use runtime
type metadata to classify an error without calling application methods or
reflecting over values/fields. Other scalar capture uses typed readers. Opt-in `stringer: true` calls are
protected in the generated runtime rather than injecting recovery into application
packages; formatting panics omit that attribute. Application panic propagation
is preserved. No automatic object serialization is performed. See [error classification](POLICY.md#error-type-classification-attributes).

Helpers return a primitive value and availability flag. Wrong types, nil paths,
unsigned overflow above `math.MaxInt64`, and non-finite floats are omitted. Zero,
false, and empty string remain valid values. Privacy/classification/cardinality
checks run before generation. Generation fails without partial output for
unsupported captures. Review explicitly configured constants because they remain
in policies, locks, and generated files.

## Generics and upstream limits

The pin replaces generic HookContext parameter/result APIs with panics.
OTelPlan uses direct hook parameters for generic root spans, errors, and concrete
captures; context replacement remains rejected. See
[upstream issue 1280](https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation/issues/1280).
Captures requiring an unbound target type parameter, such as `Request[T]`, cannot
be named by the generated helper and are rejected.

Some generic receiver after-trampoline calls cannot infer type arguments when
results do not carry them. The retained regression expects a failed build and
verifies no binary publication or source modification. The fix for
[upstream issue 1218](https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation/issues/1218)
is merged upstream but absent from v1.1.0. Upstream issue closure does not change
the capabilities of this pin.

The compiler identifies command packages with `-p main`, losing their canonical
import identity. The pinned file predicates do not establish command-specific
scope. OTelPlan rejects main-package targets before generation to prevent wider
selection than the resolved plan.

Variadic application-defined element types require a verified naming/scoping
strategy. Importing the application into generated hooks could introduce cycles
or initializer side effects, so OTelPlan rejects them. Deferred after hooks do
not expose application panic values; no panic observation is advertised.

## Compile/build integration

`RenderBundle` collects hooks, exact `*.otelc.yaml` rules, optional accessor helper
files/provider stub, pinned standalone runtime module/checksums, and
`manifest.json`. Payload files have SHA-256 hashes; the manifest does not hash
itself. Compile stages and compiles the generated module, verifies its artifacts,
and publishes the bundle. It reuses identical output and validates existing file
ownership before `--clean` replacement.

Plans of up to 64 targets retain `hooks/hooks.go` and `rules/hooks.otelc.yaml`.
Larger plans sort exact targets into hook packages containing at most 64 targets,
with corresponding rule files. The pin reparses a complete hook file for each
hook lookup, so bounded packages avoid repeatedly parsing the entire plan.
Hook names, selection, context/error behavior, and attribute capture stay the
same. Cross-package duplicate identities are validated before rendering, and
the manifest inventories every generated file. Existing large-plan output must
be regenerated through normal ownership checks when adopting this layout.

Build generates the bundle, copies modules/workspaces/local replacements, adds
the runtime, verifies analyzed application and runtime module selection, invokes
the verified backend, checks artifact integrity again, hashes outputs, and
publishes them. Temporary copies are removed. Neither command writes resolution
lock state. See [CLI contracts](CLI.md#lock-ownership) for independent ownership
of lock resolution and build metadata.

If the generated runtime requires a newer Go version than the workspace
declares, build raises the directive in the disposable copy. It preserves the
workspace's Go compatibility defaults and leaves the original workspace and
module files intact.

If the pinned runtime would change an older OpenTelemetry dependency selected
by the application, the existing module selection check rejects the build.
Update the application's dependency graph explicitly and review lock drift
before rebuilding.

## Vendor builds

Vendor discovery honors explicit module mode and fingerprints vendor metadata.
Build uses `go work vendor` in the disposable combined workspace so the runtime
and its pinned dependencies are available alongside application dependencies.

Application vendor files must match the regenerated copies byte-for-byte.
Additional files in analyzed vendor directories, modified vendor code, or module
selection changes cause failure. There is no silent fallback to module mode and
no rewrite of the source vendor tree. Modules needed for vendoring must be
available in the module cache, including for `--offline`; an existing vendor tree
alone cannot supply the added runtime dependencies.

## Verification

From OTelPlan with the built backend:

```sh
OTELPLAN_OTELC=/absolute/path/to/otelc go test ./internal/backend/otelc
OTELPLAN_OTELC=/absolute/path/to/otelc go test ./internal/cli
OTELPLAN_OTELC=/absolute/path/to/otelc go test -race -timeout=20m ./...
```

Tests verify executable identity, generated rules/hooks/accessors, private and
imported types, exact targets, parentage, returned errors, nil omission, no-op
telemetry, panic propagation, variadics, generic root captures, concurrent calls,
module/vendor isolation, artifact checks, and source immutability. Architecture
E2E tests independently cover cold-cache online and prepared-cache offline paths.
See [testing](DEVELOPMENT.md) and the
[fixture README](../internal/cli/testdata/architectures/README.md).

## Shadowed recovery builtin

The v1.1.0 trampoline emits an unqualified `recover()` inside the application
package. A package-level function named `recover` can therefore crash an
instrumented application even without attribute capture. The retained
`TestPinnedBackendShadowedRecoverLimitation` reproduces the failed application
and checks source preservation. See the
[pinned trampoline template](https://github.com/open-telemetry/opentelemetry-go-compile-instrumentation/blob/449ee08a682586adb177e4402845ed404565879f/tool/internal/instrument/impl.tmpl#L79).
OTelPlan's Stringer guard lives in its controlled generated runtime and does not
introduce another application-level recovery call. Discovery records package-level
bindings and file-local import aliases that hide the builtin. Backend validation
rejects selected targets in those scopes with `OTP5001` before lock, compile, or
build publication. Local variables and receiver methods named `recover` do not
hide the builtin in a package-level trampoline and remain supported. Unselected
packages and unaffected files remain usable.

## Returned errors and formatting panics

For each configured error result index:

- non-nil error -> `RecordError`;
- set error status with a bounded description strategy;
- do not emit unbounded error strings as attributes;
- do not alter returned error.

`RecordError` includes application error text in the exception event. The fixed
status description does not redact that event. See [error-message privacy](POLICY.md#returned-error-messages).

If the error's `Error()` method panics during recording, a guard around that
recording call keeps the error status and emits one exception event with the
constant message `error message unavailable`. It omits the formatting panic value
and unavailable exception type. Normal formatting runs once; disabled recording
and noop telemetry do not invoke it. Application-body panics still propagate.
