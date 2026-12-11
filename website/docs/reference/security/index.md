---
sidebar_position: 5
title: Security
description: RBAC, credential management, pod security, and best practices
slug: /security
---

# Security

kubeadp follows the principle of least privilege: the controller holds minimal cluster permissions, every REST route is protected by a default-deny authorization table, and secrets stay out of job sandboxes.

- [**Authentication**](authentication.md) — how users sign in to the dashboard (Kubernetes bearer tokens or an external OIDC provider), session handling, and how to turn login off.
- [**Authorization**](authorization.md) — RBAC roles for the web UI and CLI, the REST API authorization matrix, and the A2A mesh.
- [**Credentials**](credentials.md) — mounting secrets into Agents, Git authentication for private repositories, and how worker credentials are protected.
- [**Hardening**](hardening.md) — controller and Agent pod security, sandbox isolation, share link security, and best practices.

Enterprise network trust (custom CA certificates, HTTP/HTTPS proxies, private registry authentication) is covered in [Enterprise](../enterprise.md).

Use the sidebar to the right, or continue to [Authentication](authentication.md) to get started.
