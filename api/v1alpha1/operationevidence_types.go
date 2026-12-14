package v1alpha1

import (
	"bytes"
	"encoding/json"
)

// ResourceSnapshot 是执行前后的对象证据；Payload 仅允许由具体工具声明的少量字段。
type ResourceSnapshot struct {
	UID             string         `json:"uid,omitempty"`
	ResourceVersion string         `json:"resourceVersion,omitempty"`
	ObjectHash      string         `json:"objectHash,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// Matches 判断对象是否仍是同一 UID、版本和完整哈希，避免把漂移对象当作 preimage。
func (s *ResourceSnapshot) Matches(other *ResourceSnapshot) bool {
	if s == nil || other == nil || s.UID == "" || s.UID != other.UID ||
		s.ResourceVersion == "" || s.ResourceVersion != other.ResourceVersion ||
		s.ObjectHash == "" || s.ObjectHash != other.ObjectHash {
		return false
	}
	before, beforeErr := json.Marshal(s.Payload)
	after, afterErr := json.Marshal(other.Payload)
	return beforeErr == nil && afterErr == nil && bytes.Equal(before, after)
}

// DesiredState 是声明式执行计划证据；fieldManager 与 payload 由执行器校验。
type DesiredState struct {
	PatchType    string         `json:"patchType"`
	FieldManager string         `json:"fieldManager"`
	ObjectHash   string         `json:"objectHash,omitempty"`
	Payload      map[string]any `json:"payload"`
}

// OperationEvidence 记录一个操作的 before/desired/after；序号与 spec.operations 一一对应。
type OperationEvidence struct {
	Operation int               `json:"operation"`
	Before    *ResourceSnapshot `json:"before,omitempty"`
	Desired   *DesiredState     `json:"desired,omitempty"`
	After     *ResourceSnapshot `json:"after,omitempty"`
}
