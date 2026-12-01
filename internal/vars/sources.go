package vars

import "slices"

const (
	sourceWebIDE                      = "webide"
	sourceExternal                    = "external"
	sourceOndemandDastScan            = "ondemand_dast_scan"
	sourceOndemandDastValidation      = "ondemand_dast_validation"
	sourceSecurityOrchestrationPolicy = "security_orchestration_policy"
	sourceContainerRegistryPush       = "container_registry_push"
	sourceDuoWorkflow                 = "duo_workflow"
	sourcePipelineExecutionPolicy     = "pipeline_execution_policy_schedule"
	sourceDependencyManagement        = "dependency_management_security_update"
)

func PipelineSources() []string {
	return []string{
		sourcePush,
		sourceWeb,
		sourceTrigger,
		sourceSchedule,
		sourceAPI,
		sourceExternal,
		sourcePipeline,
		sourceChat,
		sourceWebIDE,
		sourceMR,
		sourceExternalPR,
		sourceParentPipeline,
		sourceOndemandDastScan,
		sourceOndemandDastValidation,
		sourceSecurityOrchestrationPolicy,
		sourceContainerRegistryPush,
		sourceDuoWorkflow,
		sourcePipelineExecutionPolicy,
		sourceDependencyManagement,
	}
}

func IsPipelineSource(s string) bool {
	return slices.Contains(PipelineSources(), s)
}
