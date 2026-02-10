/*
Copyright 2025 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:storageversion
// +kubebuilder:resource:categories=gateway-api,shortName=xges
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
//
// GatewayExternalService is a Direct Attached Policy.
// +kubebuilder:metadata:labels="gateway.networking.k8s.io/policy=Direct"

// XGatewayExternalService defines an external gRPC or HTTP service to attach
// to Gateway API resources for request processing (authorization, rate
// limiting, tracing). The gateway implementation translates this into whatever
// internal mechanism it uses (Envoy filters, WASM plugins, etc.).
type XGatewayExternalService struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the desired state of XGatewayExternalService.
	// +required
	Spec GatewayExternalServiceSpec `json:"spec"`

	// Status defines the current state of XGatewayExternalService.
	// +optional
	Status PolicyStatus `json:"status,omitempty"`
}

// XGatewayExternalServiceList contains a list of XGatewayExternalService resources.
// +kubebuilder:object:root=true
type XGatewayExternalServiceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []XGatewayExternalService `json:"items"`
}

// GatewayExternalServiceSpec defines the desired state of
// XGatewayExternalService.
//
// +kubebuilder:validation:XValidation:message="sectionName must not be set when targetRef kind is Gateway",rule="(self.targetRef.kind == 'Gateway') ? !has(self.targetRef.sectionName) : true"
type GatewayExternalServiceSpec struct {
	// TargetRef identifies the Gateway API resource to attach this external
	// service to. Supports Gateway (applies to all routes unless overridden)
	// and HTTPRoute (applies to matching routes). When targeting an HTTPRoute,
	// sectionName can be used to target a specific HTTPRouteRule by name.
	//
	// +required
	// +kubebuilder:validation:XValidation:message="targetRef group must be gateway.networking.k8s.io",rule="self.group == 'gateway.networking.k8s.io'"
	// +kubebuilder:validation:XValidation:message="targetRef kind must be Gateway or HTTPRoute",rule="self.kind == 'Gateway' || self.kind == 'HTTPRoute'"
	TargetRef LocalPolicyTargetReferenceWithSectionName `json:"targetRef"`

	// Type determines the external service protocol and Envoy filter used.
	// ExtAuth uses the ext_authz protocol, RateLimit uses the RLS protocol,
	// and Tracing uses the OTLP protocol.
	//
	// +required
	// +kubebuilder:validation:Enum=ExtAuth;RateLimit;Tracing
	Type ExternalServiceType `json:"type"`

	// Priority controls ordering among XGatewayExternalService resources
	// targeting the same resource. Lower values execute first. For example,
	// setting ExtAuth at priority 10 and RateLimit at priority 20 ensures
	// auth runs before rate limiting, making auth output available as dynamic
	// metadata for rate limit descriptors.
	//
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	Priority *int32 `json:"priority,omitempty"`

	// Endpoint defines the backend service to call.
	//
	// +required
	Endpoint ExternalServiceEndpoint `json:"endpoint"`

	// FailureMode defines behavior when the backend service is unreachable.
	// Deny rejects the request (returning 5xx). Allow permits the request
	// to proceed without the external service response.
	//
	// +optional
	// +kubebuilder:default=Deny
	// +kubebuilder:validation:Enum=Deny;Allow
	FailureMode *FailureModeType `json:"failureMode,omitempty"`

	// Timeout is the maximum time to wait for a response from the backend
	// service. If the timeout is reached, the behavior is determined by
	// FailureMode.
	//
	// +optional
	Timeout *Duration `json:"timeout,omitempty"`

	// Data contains static and dynamic key-value pairs to include in requests
	// to the backend service. Interpretation depends on the Type field:
	//
	// For ExtAuth:
	//   - "host" key maps to CheckRequest.attributes.context_extensions["host"]
	//   - Other keys map to CheckRequest.attributes.metadata_context fields
	//
	// For RateLimit:
	//   - "domain" key maps to RateLimitRequest.domain
	//   - Other keys become descriptor entries
	//   - Values referencing dynamic metadata use the syntax:
	//     {metadata.<filter_name>.<path>}
	//
	// For Tracing:
	//   - Provider-specific configuration (sampling rate, tags, etc.)
	//
	// +optional
	Data map[string]string `json:"data,omitempty"`
}

// ExternalServiceType defines the type of external service, which determines
// the wire protocol and Envoy filter used.
//
// +kubebuilder:validation:Enum=ExtAuth;RateLimit;Tracing
type ExternalServiceType string

const (
	// ExternalServiceTypeExtAuth uses the Envoy ext_authz protocol.
	// The backend receives a CheckRequest and returns a CheckResponse.
	ExternalServiceTypeExtAuth ExternalServiceType = "ExtAuth"

	// ExternalServiceTypeRateLimit uses the Envoy RLS protocol.
	// The backend receives a RateLimitRequest and returns a RateLimitResponse.
	ExternalServiceTypeRateLimit ExternalServiceType = "RateLimit"

	// ExternalServiceTypeTracing uses the OTLP protocol for distributed
	// tracing.
	ExternalServiceTypeTracing ExternalServiceType = "Tracing"
)

// ExternalServiceEndpoint defines the backend service to call.
type ExternalServiceEndpoint struct {
	// Host is the FQDN of the backend service.
	//
	// +required
	Host PreciseHostname `json:"host"`

	// Port is the port number of the backend service.
	//
	// +required
	// +kubebuilder:validation:XValidation:message="port must be between 1 and 65535",rule="self >= 1 && self <= 65535"
	Port PortNumber `json:"port"`

	// Protocol is the application protocol used to communicate with the
	// backend service.
	//
	// +required
	// +kubebuilder:validation:Enum=GRPC;HTTP
	Protocol ExternalServiceProtocol `json:"protocol"`
}

// NOTE: TLS configuration for the connection to the backend service is
// handled by BackendTLSPolicy targeting the backend Service, not by this
// resource. See BackendTLSPolicy for CA certificate refs, hostname
// validation, and mTLS configuration.

// ExternalServiceProtocol defines the protocol used to communicate with the
// backend service.
//
// +kubebuilder:validation:Enum=GRPC;HTTP
type ExternalServiceProtocol string

const (
	// ExternalServiceProtocolGRPC indicates gRPC communication.
	ExternalServiceProtocolGRPC ExternalServiceProtocol = "GRPC"

	// ExternalServiceProtocolHTTP indicates HTTP communication.
	ExternalServiceProtocolHTTP ExternalServiceProtocol = "HTTP"
)

// FailureModeType defines the behavior when the backend service is
// unreachable or returns an error.
//
// +kubebuilder:validation:Enum=Deny;Allow
type FailureModeType string

const (
	// FailureModeDeny rejects the request when the backend is unreachable.
	FailureModeDeny FailureModeType = "Deny"

	// FailureModeAllow permits the request to proceed when the backend is
	// unreachable.
	FailureModeAllow FailureModeType = "Allow"
)
