#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Generate an OpenAPI 3.1 description for the kubeadp REST API trial slice.

Object schemas (spec and status) are extracted directly from deploy/crds/*.yaml
rather than typed by hand. Response envelopes, status codes, and links mirror
internal/server/handlers/ and internal/server/types/types.go.

Slice operations (17 total, nothing outside this slice):
  - jobs:          list, create, get, patch, delete
  - agentsessions: list, create, get, patch, delete
  - cronjobs:      list, create, get, patch, delete
  - agents:        list
  - projects:      list
"""

from __future__ import annotations

import argparse
import copy
import json
from pathlib import Path
from typing import Any

import yaml

REPO_ROOT = Path(__file__).resolve().parents[3]
CRDS_DIR = REPO_ROOT / "deploy" / "crds"

CRD_FILES = {
    "Job": "kubeadp.io_jobs.yaml",
    "AgentSession": "kubeadp.io_agentsessions.yaml",
    "CronJob": "kubeadp.io_cronjobs.yaml",
    "Agent": "kubeadp.io_agents.yaml",
    "Project": "kubeadp.io_projects.yaml",
}


def _convert_k8s_schema_to_oas31(node: Any) -> Any:
    """Recursively convert a Kubernetes OpenAPI v3 CRD schema node to OpenAPI 3.1."""
    if isinstance(node, list):
        return [_convert_k8s_schema_to_oas31(item) for item in node]
    if not isinstance(node, dict):
        return node

    out: dict[str, Any] = {}
    is_int_or_string = bool(node.get("x-kubernetes-int-or-string"))
    is_nullable = bool(node.get("nullable"))
    preserve_unknown = bool(node.get("x-kubernetes-preserve-unknown-fields"))

    for key, val in node.items():
        if key.startswith("x-kubernetes-"):
            continue
        if key == "nullable":
            continue
        if key == "format" and is_int_or_string:
            continue
        if key == "pattern" and isinstance(val, str) and r"\p{Cc}" in val:
            # Python/Hypothesis regex generation does not support Unicode \p{Cc};
            # keep the equivalent ASCII control-character exclusion range.
            out[key] = val.replace(r"\p{Cc}", r"\x00-\x1f\x7f")
            continue
        out[key] = _convert_k8s_schema_to_oas31(val)

    if is_int_or_string:
        out["oneOf"] = [{"type": "integer"}, {"type": "string"}]
        out.pop("type", None)

    if is_nullable and "type" in out:
        t = out["type"]
        if isinstance(t, str):
            out["type"] = [t, "null"]
        elif isinstance(t, list) and "null" not in t:
            out["type"] = [*t, "null"]

    if preserve_unknown and "additionalProperties" not in out:
        out["additionalProperties"] = True

    return out


def load_crd_object_schemas(crds_dir: Path = CRDS_DIR) -> dict[str, dict[str, Any]]:
    """Load spec and status schemas for the slice CRDs from deploy/crds/*.yaml."""
    schemas: dict[str, dict[str, Any]] = {}
    for kind, filename in CRD_FILES.items():
        crd_path = crds_dir / filename
        with crd_path.open("r", encoding="utf-8") as fh:
            doc = yaml.safe_load(fh)
        versions = doc["spec"]["versions"]
        version_doc = next((v for v in versions if v.get("storage")), versions[0])
        root = version_doc["schema"]["openAPIV3Schema"]
        props = root.get("properties", {})
        spec_schema = _convert_k8s_schema_to_oas31(copy.deepcopy(props.get("spec", {"type": "object"})))
        status_schema = _convert_k8s_schema_to_oas31(copy.deepcopy(props.get("status", {"type": "object"})))
        schemas[f"{kind}Spec"] = spec_schema
        schemas[f"{kind}Status"] = status_schema
    return schemas


def _ref(name: str) -> dict[str, str]:
    return {"$ref": f"#/components/schemas/{name}"}


def _error_response(description: str) -> dict[str, Any]:
    return {
        "description": description,
        "content": {"application/json": {"schema": _ref("ErrorResponse")}},
    }


def _json_response(description: str, schema: dict[str, Any], links: dict[str, Any] | None = None) -> dict[str, Any]:
    resp: dict[str, Any] = {
        "description": description,
        "content": {"application/json": {"schema": schema}},
    }
    if links:
        resp["links"] = links
    return resp


def _namespace_param(default_ns: str | None = None) -> dict[str, Any]:
    schema: dict[str, Any] = {"type": "string", "minLength": 1}
    if default_ns:
        schema["enum"] = [default_ns]
        schema["default"] = default_ns
    return {
        "name": "namespace",
        "in": "path",
        "required": True,
        "description": "Kubernetes namespace containing the resources.",
        "schema": schema,
    }


def _name_param(resource: str) -> dict[str, Any]:
    return {
        "name": "name",
        "in": "path",
        "required": True,
        "description": f"Name of the {resource} resource.",
        "schema": {
            "type": "string",
            "minLength": 1,
            "maxLength": 63,
            "pattern": "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$",
        },
    }


def _list_query_params() -> list[dict[str, Any]]:
    return [
        {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 1000}},
        {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0}},
        {"name": "name", "in": "query", "schema": {"type": "string"}},
        {"name": "sortOrder", "in": "query", "schema": {"type": "string", "enum": ["asc", "desc"]}},
    ]


def _pick_spec_props(crd_spec: dict[str, Any], names: list[str]) -> dict[str, Any]:
    props = crd_spec.get("properties", {})
    return {k: copy.deepcopy(props[k]) for k in names if k in props}


def build_openapi_spec(
    namespace: str | None = None,
    crds_dir: Path = CRDS_DIR,
    agent_name: str = "trial-agent",
    project_name: str = "trial-project",
    model_name: str = "trial-model",
) -> dict[str, Any]:
    """Build the OpenAPI 3.1.0 document for the API trial slice."""
    crd_schemas = load_crd_object_schemas(crds_dir)

    job_spec = crd_schemas["JobSpec"]
    session_spec = crd_schemas["AgentSessionSpec"]
    cronjob_spec = crd_schemas["CronJobSpec"]

    components_schemas: dict[str, Any] = {
        **crd_schemas,
        # Shared envelopes from internal/server/types/types.go
        "ErrorResponse": {
            "type": "object",
            "required": ["error", "code"],
            "properties": {
                "error": {"type": "string"},
                "message": {"type": "string"},
                "code": {"oneOf": [{"type": "integer"}, {"type": "string"}]},
            },
        },
        "Pagination": {
            "type": "object",
            "required": ["limit", "offset", "totalCount", "hasMore"],
            "properties": {
                "limit": {"type": "integer"},
                "offset": {"type": "integer"},
                "totalCount": {"type": "integer"},
                "hasMore": {"type": "boolean"},
            },
        },
        "Condition": {
            "type": "object",
            "required": ["type", "status"],
            "properties": {
                "type": {"type": "string"},
                "status": {"type": "string"},
                "reason": {"type": "string"},
                "message": {"type": "string"},
            },
        },
        "AgentReference": {
            "type": "object",
            "required": ["name"],
            "additionalProperties": False,
            "properties": {
                "name": {"type": "string", "minLength": 1, "example": agent_name},
            },
        },
        # --- Job slice schemas (internal/server/types/types.go & job_handler.go) ---
        "CreateJobRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["description", "agentRef", "project", "model"],
            "example": {
                "description": "API trial job",
                "displayName": "Trial Job",
                "agentRef": {"name": agent_name},
                "project": project_name,
                "model": model_name,
            },
            "properties": {
                "name": {
                    "type": "string",
                    "minLength": 1,
                    "maxLength": 63,
                    "pattern": "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$",
                },
                "description": {"type": "string", "minLength": 1, "example": "API trial job"},
                "agentRef": _ref("AgentReference"),
                "project": {"type": "string", "minLength": 1, "example": project_name},
                "model": {"type": "string", "minLength": 1, "example": model_name},
                **_pick_spec_props(
                    job_spec,
                    [
                        "displayName",
                        "repository",
                        "gitRef",
                        "effort",
                        "sandbox",
                        "addDirs",
                        "plan",
                        "proxy",
                        "fromWorktree",
                        "contexts",
                        "access",
                        "credentials",
                        "grants",
                        "skills",
                        "mcpServers",
                        "instructions",
                    ],
                ),
            },
        },
        "PatchJobRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["spec"],
            "example": {"spec": {"displayName": "Updated Trial Job"}},
            "properties": {
                "generation": {"type": "integer", "format": "int64", "minimum": 0},
                "spec": {
                    "type": "object",
                    "additionalProperties": False,
                    "required": ["displayName"],
                    "properties": {
                        "displayName": {"type": "string", "minLength": 1, "maxLength": 120},
                    },
                },
            },
        },
        "JobResponse": {
            "type": "object",
            "required": ["name", "namespace", "phase", "createdAt"],
            "properties": {
                "name": {"type": "string"},
                "namespace": {"type": "string"},
                "phase": {"type": "string"},
                "displayName": {"type": "string"},
                "description": {"type": "string"},
                "agentRef": _ref("AgentReference"),
                "timeout": {"type": "string"},
                "project": {"type": "string"},
                "repository": {"type": "string"},
                "model": {"type": "string"},
                "createdAt": {"type": "string", "format": "date-time"},
                "conditions": {"type": "array", "items": _ref("Condition")},
                "labels": {"type": "object", "additionalProperties": {"type": "string"}},
                "resourceVersion": {"type": "string"},
                "generation": {"type": "integer", "format": "int64"},
                "access": job_spec.get("properties", {}).get("access", {"type": "object"}),
            },
        },
        "JobListResponse": {
            "type": "object",
            "required": ["jobs", "total"],
            "properties": {
                "jobs": {"type": "array", "items": _ref("JobResponse")},
                "total": {"type": "integer"},
                "pagination": _ref("Pagination"),
            },
        },
        # --- AgentSession slice schemas (internal/server/types/types.go & agentsession_handler.go) ---
        "CreateAgentSessionRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["agentName", "project", "model"],
            "example": {
                "displayName": "Trial Session",
                "agentName": agent_name,
                "project": project_name,
                "model": model_name,
            },
            "properties": {
                "name": {
                    "type": "string",
                    "minLength": 1,
                    "maxLength": 63,
                    "pattern": "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$",
                },
                "agentName": {"type": "string", "minLength": 1, "example": agent_name},
                "project": {"type": "string", "minLength": 1, "example": project_name},
                "model": {"type": "string", "minLength": 1, "example": model_name},
                "repoURL": {"type": "string"},
                "repoRef": {"type": "string"},
                "instructionsName": {"type": "string"},
                "instructionsKey": {"type": "string"},
                **_pick_spec_props(
                    session_spec,
                    ["displayName", "repository", "baseBranch", "sandbox", "access"],
                ),
                "spec": _ref("AgentSessionSpec"),
            },
            "anyOf": [{"required": ["name"]}, {"required": ["displayName"]}],
        },
        "PatchAgentSessionRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["spec"],
            "example": {"spec": {"displayName": "Updated Trial Session"}},
            "properties": {
                "generation": {"type": "integer", "format": "int64", "minimum": 0},
                "spec": {
                    "type": "object",
                    "additionalProperties": False,
                    "properties": _pick_spec_props(
                        session_spec,
                        [
                            "displayName",
                            "suspended",
                            "sandbox",
                            "baseBranch",
                            "model",
                            "readinessPollSecs",
                            "hangTimeoutSecs",
                            "killGraceSecs",
                        ],
                    ),
                },
            },
        },
        "AgentSessionResponse": {
            "type": "object",
            "required": ["name", "displayName", "namespace", "agentName", "project", "phase", "paused", "controlled", "createdAt"],
            "properties": {
                "name": {"type": "string"},
                "id": {"type": "string"},
                "repository": {"type": "string"},
                "branch": {"type": "string"},
                "baseBranch": {"type": "string"},
                "workDir": {"type": "string"},
                "displayName": {"type": "string"},
                "namespace": {"type": "string"},
                "agentName": {"type": "string"},
                "project": {"type": "string"},
                "engine": {"type": "string"},
                "phase": {"type": "string"},
                "paused": {"type": "boolean"},
                "controlled": {"type": "boolean"},
                "createdAt": {"type": "string", "format": "date-time"},
                "conditions": {"type": "array", "items": _ref("Condition")},
                "resourceVersion": {"type": "string"},
                "generation": {"type": "integer", "format": "int64"},
                "rawSpec": _ref("AgentSessionSpec"),
            },
        },
        "AgentSessionListResponse": {
            "type": "object",
            "required": ["sessions", "total"],
            "properties": {
                "sessions": {"type": "array", "items": _ref("AgentSessionResponse")},
                "total": {"type": "integer"},
                "pagination": _ref("Pagination"),
            },
        },
        # --- CronJob slice schemas (internal/server/types/types.go & cronjob_handler.go) ---
        "CreateCronJobRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["schedule", "agentRef", "project", "model"],
            "example": {
                "schedule": "0 * * * *",
                "displayName": "Trial CronJob",
                "agentRef": {"name": agent_name},
                "project": project_name,
                "model": model_name,
            },
            "properties": {
                "name": {
                    "type": "string",
                    "minLength": 1,
                    "maxLength": 63,
                    "pattern": "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$",
                },
                "agentRef": _ref("AgentReference"),
                "project": {"type": "string", "minLength": 1, "example": project_name},
                "model": {"type": "string", "minLength": 1, "example": model_name},
                "timeout": {"type": "string"},
                "jobTemplateAnnotations": {"type": "object", "additionalProperties": {"type": "string"}},
                **_pick_spec_props(
                    cronjob_spec,
                    ["schedule", "timeZone", "concurrencyPolicy", "suspend", "skipOnFailure", "startingDeadlineSeconds", "maxRetainedJobs"],
                ),
                **_pick_spec_props(
                    job_spec,
                    ["displayName", "repository", "gitRef", "effort", "sandbox", "contexts", "access", "grants", "skills", "credentials", "mcpServers", "instructions"],
                ),
                "description": {"type": "string"},
            },
        },
        "PatchCronJobRequest": {
            "type": "object",
            "additionalProperties": False,
            "required": ["spec"],
            "example": {"spec": {"suspend": True}},
            "properties": {
                "generation": {"type": "integer", "format": "int64", "minimum": 0},
                "spec": {
                    "type": "object",
                    "additionalProperties": False,
                    "properties": _pick_spec_props(
                        cronjob_spec,
                        ["schedule", "timeZone", "concurrencyPolicy", "suspend", "skipOnFailure", "startingDeadlineSeconds", "maxRetainedJobs"],
                    ),
                },
            },
        },
        "CronJobResponse": {
            "type": "object",
            "required": ["name", "namespace", "schedule", "concurrencyPolicy", "suspend", "active", "totalExecutions", "jobTemplate", "createdAt"],
            "properties": {
                "name": {"type": "string"},
                "namespace": {"type": "string"},
                "schedule": {"type": "string"},
                "timeZone": {"type": "string"},
                "concurrencyPolicy": {"type": "string"},
                "suspend": {"type": "boolean"},
                "maxRetainedJobs": {"type": "integer"},
                "active": {"type": "integer"},
                "totalExecutions": {"type": "integer"},
                "jobTemplate": {"type": "object"},
                "spec": _ref("CronJobSpec"),
                "createdAt": {"type": "string", "format": "date-time"},
                "labels": {"type": "object", "additionalProperties": {"type": "string"}},
                "conditions": {"type": "array", "items": _ref("Condition")},
                "resourceVersion": {"type": "string"},
                "generation": {"type": "integer", "format": "int64"},
            },
        },
        "CronJobListResponse": {
            "type": "object",
            "required": ["cronJobs", "total"],
            "properties": {
                "cronJobs": {"type": "array", "items": _ref("CronJobResponse")},
                "total": {"type": "integer"},
                "pagination": _ref("Pagination"),
            },
        },
        # --- Agent read-only slice schema ---
        "AgentResponse": {
            "type": "object",
            "required": ["name", "namespace", "credentialsCount", "pluginsCount", "createdAt"],
            "properties": {
                "name": {"type": "string"},
                "namespace": {"type": "string"},
                "credentialsCount": {"type": "integer"},
                "pluginsCount": {"type": "integer"},
                "createdAt": {"type": "string", "format": "date-time"},
                "conditions": {"type": "array", "items": _ref("Condition")},
                "resourceVersion": {"type": "string"},
                "generation": {"type": "integer", "format": "int64"},
                "spec": _ref("AgentSpec"),
            },
        },
        "AgentListResponse": {
            "type": "object",
            "required": ["agents", "total"],
            "properties": {
                "agents": {"type": "array", "items": _ref("AgentResponse")},
                "total": {"type": "integer"},
                "pagination": _ref("Pagination"),
            },
        },
        # --- Project read-only slice schema ---
        "ProjectResponse": {
            "type": "object",
            "required": ["name", "repos", "agents", "valid"],
            "properties": {
                "name": {"type": "string"},
                "namespace": {"type": "string"},
                "generation": {"type": "integer", "format": "int64"},
                "displayName": {"type": "string"},
                "description": {"type": "string"},
                "repos": {"type": "array", "items": {"type": "object"}},
                "agents": {"type": "array", "items": {"type": "string"}},
                "valid": {"type": "boolean"},
                "spec": _ref("ProjectSpec"),
                "conditions": {"type": "array", "items": _ref("Condition")},
            },
        },
        "ProjectListResponse": {
            "type": "object",
            "required": ["projects"],
            "properties": {
                "projects": {"type": "array", "items": _ref("ProjectResponse")},
            },
        },
    }

    ns_param = _namespace_param(namespace)

    def crud_paths(
        resource: str,
        tag: str,
        list_schema: str,
        item_schema: str,
        create_schema: str,
        patch_schema: str,
        sources: dict[str, str],
    ) -> dict[str, Any]:
        coll_path = f"/api/v1/namespaces/{{namespace}}/{resource}/"
        item_path = f"/api/v1/namespaces/{{namespace}}/{resource}/{{name}}"
        singular = resource.rstrip("s")
        get_op_id = f"get_{singular}"
        patch_op_id = f"patch_{singular}"
        delete_op_id = f"delete_{singular}"
        return {
            coll_path: {
                "parameters": [ns_param],
                "get": {
                    "operationId": f"list_{resource}",
                    "tags": [tag],
                    "summary": f"List {resource} in a namespace",
                    "x-handler-source": sources["list"],
                    "parameters": _list_query_params(),
                    "responses": {
                        "200": _json_response(f"List of {resource}", _ref(list_schema)),
                        "400": _error_response("Invalid filter parameters"),
                        "401": _error_response("Unauthorized"),
                        "403": _error_response("Forbidden"),
                    },
                },
                "post": {
                    "operationId": f"create_{singular}",
                    "tags": [tag],
                    "summary": f"Create a {singular}",
                    "x-handler-source": sources["create"],
                    "requestBody": {
                        "required": True,
                        "content": {"application/json": {"schema": _ref(create_schema)}},
                    },
                    "responses": {
                        "201": _json_response(
                            f"Created {singular}",
                            _ref(item_schema),
                            links={
                                f"GetCreated{tag}": {
                                    "operationId": get_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$response.body#/name",
                                    },
                                },
                                f"PatchCreated{tag}": {
                                    "operationId": patch_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$response.body#/name",
                                    },
                                },
                                f"DeleteCreated{tag}": {
                                    "operationId": delete_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$response.body#/name",
                                    },
                                },
                            },
                        ),
                        "400": _error_response("Invalid request body or missing required field"),
                        "401": _error_response("Unauthorized"),
                        "403": _error_response("Forbidden"),
                        "404": _error_response("Referenced agent not found"),
                        "409": _error_response("Resource already exists"),
                        "422": _error_response("Agent does not host this resource kind"),
                    },
                },
            },
            item_path: {
                "parameters": [ns_param, _name_param(singular)],
                "get": {
                    "operationId": get_op_id,
                    "tags": [tag],
                    "summary": f"Get a {singular}",
                    "x-handler-source": sources["get"],
                    "responses": {
                        "200": _json_response(f"{tag} resource", _ref(item_schema)),
                        "401": _error_response("Unauthorized"),
                        "403": _error_response("Forbidden"),
                        "404": _error_response(f"{tag} not found"),
                    },
                },
                "patch": {
                    "operationId": patch_op_id,
                    "tags": [tag],
                    "summary": f"Patch a {singular}",
                    "x-handler-source": sources["patch"],
                    "requestBody": {
                        "required": True,
                        "content": {"application/json": {"schema": _ref(patch_schema)}},
                    },
                    "responses": {
                        "200": _json_response(
                            f"Updated {singular}",
                            _ref(item_schema),
                            links={
                                f"GetPatched{tag}": {
                                    "operationId": get_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$response.body#/name",
                                    },
                                },
                                f"DeletePatched{tag}": {
                                    "operationId": delete_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$response.body#/name",
                                    },
                                },
                            },
                        ),
                        "400": _error_response("Invalid patch body or unknown field"),
                        "401": _error_response("Unauthorized"),
                        "403": _error_response("Forbidden"),
                        "404": _error_response(f"{tag} not found"),
                        "409": _error_response("Generation conflict or finished resource"),
                    },
                },
                "delete": {
                    "operationId": delete_op_id,
                    "tags": [tag],
                    "summary": f"Delete a {singular}",
                    "x-handler-source": sources["delete"],
                    "responses": {
                        "204": {
                            "description": f"{tag} deleted",
                            "links": {
                                f"GetDeleted{tag}": {
                                    "operationId": get_op_id,
                                    "parameters": {
                                        "namespace": "$request.path.namespace",
                                        "name": "$request.path.name",
                                    },
                                },
                            },
                        },
                        "401": _error_response("Unauthorized"),
                        "403": _error_response("Forbidden"),
                        "404": _error_response(f"{tag} not found"),
                    },
                },
            },
        }

    paths: dict[str, Any] = {}
    paths.update(
        crud_paths(
            "jobs",
            "Job",
            "JobListResponse",
            "JobResponse",
            "CreateJobRequest",
            "PatchJobRequest",
            {
                "list": "internal/server/handlers/job_handler.go:100",
                "create": "internal/server/handlers/job_handler.go:191",
                "get": "internal/server/handlers/job_handler.go:175",
                "patch": "internal/server/handlers/job_handler.go:402",
                "delete": "internal/server/handlers/job_handler.go:454",
            },
        )
    )
    paths.update(
        crud_paths(
            "agentsessions",
            "AgentSession",
            "AgentSessionListResponse",
            "AgentSessionResponse",
            "CreateAgentSessionRequest",
            "PatchAgentSessionRequest",
            {
                "list": "internal/server/handlers/agentsession_handler.go:57",
                "create": "internal/server/handlers/agentsession_handler.go:154",
                "get": "internal/server/handlers/agentsession_handler.go:121",
                "patch": "internal/server/handlers/agentsession_handler.go:647",
                "delete": "internal/server/handlers/agentsession_handler.go:438",
            },
        )
    )
    paths.update(
        crud_paths(
            "cronjobs",
            "CronJob",
            "CronJobListResponse",
            "CronJobResponse",
            "CreateCronJobRequest",
            "PatchCronJobRequest",
            {
                "list": "internal/server/handlers/cronjob_handler.go:48",
                "create": "internal/server/handlers/cronjob_handler.go:127",
                "get": "internal/server/handlers/cronjob_handler.go:112",
                "patch": "internal/server/handlers/cronjob_handler.go:370",
                "delete": "internal/server/handlers/cronjob_handler.go:395",
            },
        )
    )
    paths["/api/v1/namespaces/{namespace}/agents/"] = {
        "parameters": [ns_param],
        "get": {
            "operationId": "list_agents",
            "tags": ["Agent"],
            "summary": "List agents in a namespace",
            "x-handler-source": "internal/server/handlers/agent_handler.go:119",
            "parameters": _list_query_params(),
            "responses": {
                "200": _json_response("List of agents", _ref("AgentListResponse")),
                "400": _error_response("Invalid filter parameters"),
                "401": _error_response("Unauthorized"),
                "403": _error_response("Forbidden"),
            },
        },
    }
    paths["/api/v1/namespaces/{namespace}/projects"] = {
        "parameters": [ns_param],
        "get": {
            "operationId": "list_projects",
            "tags": ["Project"],
            "summary": "List projects in a namespace",
            "x-handler-source": "internal/server/handlers/projects.go:137",
            "responses": {
                "200": _json_response("List of projects", _ref("ProjectListResponse")),
                "401": _error_response("Unauthorized"),
                "403": _error_response("Forbidden"),
            },
        },
    }

    return {
        "openapi": "3.1.0",
        "info": {
            "title": "kubeadp REST API (trial slice)",
            "version": "v1alpha1",
            "description": "Generated OpenAPI 3.1 slice for jobs, agentsessions, cronjobs CRUD plus agents and projects list. Object schemas are derived from deploy/crds/*.yaml.",
        },
        "security": [{"bearerAuth": []}],
        "components": {
            "securitySchemes": {
                "bearerAuth": {
                    "type": "http",
                    "scheme": "bearer",
                }
            },
            "schemas": components_schemas,
        },
        "paths": paths,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Generate OpenAPI 3.1 slice from deploy/crds/*.yaml")
    parser.add_argument("--output", required=True, help="Output JSON path")
    parser.add_argument("--namespace", default=None, help="Restrict path parameter enum to a single namespace")
    parser.add_argument("--agent-name", default="trial-agent", help="Example agent name for generated requests")
    parser.add_argument("--project-name", default="trial-project", help="Example project name for generated requests")
    parser.add_argument("--model-name", default="trial-model", help="Example model name for generated requests")
    args = parser.parse_args(argv)

    spec = build_openapi_spec(
        namespace=args.namespace,
        agent_name=args.agent_name,
        project_name=args.project_name,
        model_name=args.model_name,
    )
    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(spec, indent=2) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
