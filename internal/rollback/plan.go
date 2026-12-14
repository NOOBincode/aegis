package rollback

import aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"

// ExecutionPlan 绑定操作意图、执行前快照与声明式期望态；不依赖具体集群客户端。
type ExecutionPlan struct {
	Operation Operation
	Before    aegisv1.ResourceSnapshot
	Desired   aegisv1.DesiredState
	After     *aegisv1.ResourceSnapshot
}
