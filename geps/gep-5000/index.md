# Gateway API Extension Proposal: GatewayExternalService

## Problem Statement

Gateway API defines how traffic is routed (Gateway, HTTPRoute) but has no standard mechanism for attaching external services to the request processing pipeline. Consumers like Kuadrant need to wire up external authorization, rate limiting, and tracing services to Gateway API resources. Today, they do this through provider-specific CRDs (Istio WasmPlugin, EnvoyFilter; Envoy Gateway EnvoyPatchPolicy, EnvoyExtensionPolicy), which:

1. Leaks provider implementation details to policy consumers
2. Creates CRD version conflicts when multiple provider instances coexist on a cluster
3. Forces consumers to implement provider-specific reconcilers for each supported gateway implementation
4. Requires consumers to bring WASM modules to work around limitations that only exist because extensions attach at the wrong level (Gateway instead of HTTPRoute)

## Background: How This Works Today (Kuadrant Case Study)

Kuadrant implements Gateway API policies (AuthPolicy, RateLimitPolicy) that attach to HTTPRoute and Gateway resources. To enforce these at the data plane, Kuadrant currently:

1. Creates an Istio **WasmPlugin** per Gateway containing a WASM binary (wasm-shim) that acts as a request router and gRPC dispatch shim
2. Creates Istio **EnvoyFilter** resources to register backend service clusters (Authorino for auth, Limitador for rate limiting, OTEL collector for tracing)
3. Creates Istio **PeerAuthentication** for mTLS between gateway and backends

The WASM module itself contains no policy logic. It is a thin layer that:
- Evaluates CEL predicates to match requests to action sets (reimplementing route matching because the WasmPlugin attaches at the Gateway level, not per-route)
- Dispatches gRPC calls to backend services using standard Envoy protocols (ext_authz CheckRequest for auth, RLS RateLimitRequest for rate limiting)
- Chains auth output into rate limit input via Envoy dynamic metadata

The CEL matching exists solely because WasmPlugin targets a Gateway, but policies target HTTPRoutes. If extensions could target HTTPRoute (and HTTPRouteRule via sectionName), the route matching is already done by the gateway and the WASM shim becomes unnecessary.

The data passing between auth and rate limiting also works natively in Envoy: ext_authz CheckResponse can write dynamic metadata, and the rate limit filter can read dynamic metadata for descriptor generation via CEL extension descriptors and for limit overrides via the dynamic_metadata field.

## Proposal: GatewayExternalService CRD

A new CRD that allows attaching external gRPC/HTTP services to Gateway API resources. The gateway implementation translates this into whatever internal mechanism it uses (Envoy filters, WASM plugins, etc.).

### Design Principles

1. **Targets Gateway API resources** -- attaches to Gateway, HTTPRoute, or specific HTTPRouteRule (via sectionName), following the Policy Attachment pattern (GEP-2648)
2. **Provider-agnostic** -- works with any Gateway API implementation backed by Envoy (Istio, Envoy Gateway, etc.)
3. **Narrow scope** -- supports only well-known external service patterns (ext_authz, rate limit, tracing), not arbitrary code execution
4. **No scripting or WASM** -- all configuration is declarative
5. **Implementation details hidden** -- consumers declare what services to call; the provider decides how to wire them up

### CRD Spec

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: <name>
  namespace: <namespace>
spec:
  # Standard Gateway API policy attachment target
  targetRef:
    group: gateway.networking.k8s.io
    kind: Gateway | HTTPRoute
    name: <resource-name>
    sectionName: <optional, listener name for Gateway or rule name for HTTPRoute>

  # Service type determines the Envoy filter and protocol used
  type: ExtAuth | RateLimit | Tracing

  # Ordering among GatewayExternalService resources targeting the same resource.
  # Lower values execute first. ExtAuth at 10, RateLimit at 20 ensures
  # auth runs before rate limiting and auth output is available as dynamic metadata.
  priority: <integer>

  # Backend service endpoint
  endpoint:
    host: <kubernetes service FQDN>
    port: <integer>
    protocol: GRPC | HTTP
    tls: NONE | SIMPLE | MUTUAL

  # Behavior when the backend is unreachable
  failureMode: Deny | Allow

  # Max time to wait for a response from the backend
  timeout: <duration>

  # Static and dynamic data to include in the request to the backend.
  # Interpretation depends on `type`:
  #
  # For ExtAuth:
  #   - "host" key maps to CheckRequest.attributes.context_extensions["host"]
  #     (used by Authorino for AuthConfig lookup)
  #   - Other keys map to CheckRequest.attributes.metadata_context fields
  #
  # For RateLimit:
  #   - "domain" key maps to RateLimitRequest.domain
  #   - Other keys become descriptor entries
  #   - Values referencing dynamic metadata use the syntax:
  #     {metadata.<filter_name>.<path>}
  #     e.g. {metadata.envoy.filters.http.ext_authz.identity.username}
  #
  # For Tracing:
  #   - Provider-specific configuration (sampling rate, tags, etc.)
  data:
    <key>: <value>
```

### Examples

#### Authenticated Rate Limiting on a Specific HTTPRoute Rule

The HTTPRoute:

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: toystore
  namespace: toystore
spec:
  parentRefs:
    - name: prod-gateway
      namespace: gateway-system
  hostnames:
    - "api.toystore.com"
    - "admin.toystore.com"
  rules:
    - name: api-routes
      matches:
        - path:
            type: PathPrefix
            value: /v1
      backendRefs:
        - name: toystore-api
          port: 8080
    - name: admin-routes
      matches:
        - path:
            type: PathPrefix
            value: /admin
      backendRefs:
        - name: toystore-admin
          port: 8080
```

External services for the API routes:

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: toystore-api-auth
  namespace: toystore
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: toystore
    sectionName: api-routes
  type: ExtAuth
  priority: 10
  endpoint:
    host: authorino.kuadrant-system.svc.cluster.local
    port: 50051
    protocol: GRPC
    tls: MUTUAL
  failureMode: Deny
  timeout: 10ms
  data:
    host: "toystore/toystore-api-auth"
---
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: toystore-api-ratelimit
  namespace: toystore
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: toystore
    sectionName: api-routes
  type: RateLimit
  priority: 20
  endpoint:
    host: limitador.kuadrant-system.svc.cluster.local
    port: 8081
    protocol: GRPC
    tls: MUTUAL
  failureMode: Allow
  timeout: 5ms
  data:
    domain: "toystore/toystore-api-rlp"
    user_id: "{metadata.envoy.filters.http.ext_authz.identity.username}"
    plan: "{metadata.envoy.filters.http.ext_authz.identity.plan}"
```

External services for the admin routes (different auth scope, tighter limits):

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: toystore-admin-auth
  namespace: toystore
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: toystore
    sectionName: admin-routes
  type: ExtAuth
  priority: 10
  endpoint:
    host: authorino.kuadrant-system.svc.cluster.local
    port: 50051
    protocol: GRPC
    tls: MUTUAL
  failureMode: Deny
  timeout: 10ms
  data:
    host: "toystore/toystore-admin-auth"
    required_role: "admin"
---
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: toystore-admin-ratelimit
  namespace: toystore
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: toystore
    sectionName: admin-routes
  type: RateLimit
  priority: 20
  endpoint:
    host: limitador.kuadrant-system.svc.cluster.local
    port: 8081
    protocol: GRPC
    tls: MUTUAL
  failureMode: Allow
  timeout: 5ms
  data:
    domain: "toystore/toystore-admin-rlp"
    user_id: "{metadata.envoy.filters.http.ext_authz.identity.username}"
```

Gateway-wide tracing:

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: otel-tracing
  namespace: gateway-system
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: Gateway
    name: prod-gateway
  type: Tracing
  endpoint:
    host: otel-collector.observability.svc.cluster.local
    port: 4317
    protocol: GRPC
    tls: NONE
  failureMode: Allow
```

#### Gateway-Level Default Auth (applies to all routes unless overridden)

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha1
kind: GatewayExternalService
metadata:
  name: default-deny-auth
  namespace: gateway-system
spec:
  targetRef:
    group: gateway.networking.k8s.io
    kind: Gateway
    name: prod-gateway
  type: ExtAuth
  priority: 10
  endpoint:
    host: authorino.kuadrant-system.svc.cluster.local
    port: 50051
    protocol: GRPC
    tls: MUTUAL
  failureMode: Deny
  timeout: 10ms
  data:
    host: "gateway-system/deny-all"
```

### How Providers Implement This

The GatewayExternalService is declarative. The gateway provider translates each resource into its native configuration. For an Envoy-based provider:

**ExtAuth** becomes:
- An Envoy ext_authz HTTP filter scoped to the target route/listener
- An Envoy cluster for the backend endpoint
- `context_extensions` and `metadata_context` populated from the `data` map
- mTLS transport socket if `tls: MUTUAL`

**RateLimit** becomes:
- An Envoy rate limit HTTP filter scoped to the target route/listener
- An Envoy cluster for the backend endpoint
- Rate limit domain from `data.domain`
- Descriptor entries from remaining `data` keys, with `{metadata.*}` references translated to dynamic metadata lookups via CEL extension descriptors
- Filter ordering (via priority) ensures it runs after ext_authz so dynamic metadata is available

**Tracing** becomes:
- An Envoy tracing provider configuration
- An Envoy cluster for the collector endpoint

The provider never exposes its internal resource types (EnvoyFilter, WasmPlugin, AuthorizationPolicy, etc.) to the consumer.

### Key Design Decisions and Rationale

1. **HTTPRoute targeting eliminates the need for WASM/CEL matching.** When extensions attach per-route (or per-rule via sectionName), the gateway has already performed route matching. The extension only sees traffic for its target. This removes the entire request-matching layer that Kuadrant's wasm-shim implements.

2. **Pipeline chaining via priority + Envoy dynamic metadata.** ext_authz CheckResponse natively supports writing dynamic metadata. The rate limit filter natively supports reading dynamic metadata for descriptor generation. Ordering is controlled by the priority field. No explicit dependency graph or pipeline abstraction needed.

3. **Single `data` map instead of protocol-specific fields.** Consumers shouldn't need to know whether a value ends up in `context_extensions`, `metadata_context`, rate limit `domain`, or descriptor entries. The provider infers the mapping from the `type` field. This keeps the API surface minimal and avoids leaking Envoy internals.

4. **Three explicit types instead of a generic "call this gRPC service."** The `type` field tells the provider which Envoy filter to use, which determines the wire protocol (ext_authz vs RLS vs OTLP) and the rejection semantics (401/403 vs 429 vs none). A generic type would require the consumer to specify the protocol, which reintroduces provider coupling.

5. **No opaque config blobs or code execution.** Unlike WasmPlugin (which carries arbitrary WASM binaries with opaque config), every field in GatewayExternalService is structured and validatable. The provider can reason about, audit, and validate the full configuration.

### What This Enables for Kuadrant

With GatewayExternalService available, Kuadrant's operator would:

1. **Stop creating WasmPlugin, EnvoyFilter, and PeerAuthentication resources entirely**
2. Reconcile AuthPolicy into a GatewayExternalService of type ExtAuth + an Authorino AuthConfig
3. Reconcile RateLimitPolicy into a GatewayExternalService of type RateLimit + Limitador limit config
4. Work identically across any Gateway API provider that implements GatewayExternalService
5. Drop the wasm-shim dependency completely

### Open Questions

1. **Defaults and overrides semantics.** When both a Gateway-targeting and HTTPRoute-targeting GatewayExternalService of the same type exist, should the HTTPRoute one replace or augment the Gateway one? Gateway API's GEP-2649 (Defaults and Overrides) provides a model for this, but it needs to be explicitly defined for this CRD.

2. **Multiple services of the same type on the same target.** Should it be valid to have two ExtAuth services on the same HTTPRoute rule? If so, how do they compose -- first match wins, all must pass, etc.?

3. **Dynamic metadata reference syntax.** The `{metadata.<filter>.<path>}` syntax in the `data` map needs formal specification. Alternatives include a structured object instead of string interpolation.

4. **Namespace boundaries.** Can a GatewayExternalService in namespace A target an HTTPRoute in namespace B? Gateway API's ReferenceGrant model may apply here.

5. **Status reporting.** The CRD needs status conditions to report whether the provider successfully configured the extension, whether the backend endpoint is reachable, etc.
