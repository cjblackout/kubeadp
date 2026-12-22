# kubeadp — Specification

This document states what kubeadp is meant to do and the rules every part follows. The program in the agent container has its own detailed specification in [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md).

## 1. Principles

### 1.1 The console can do everything the Kubernetes objects can

Anything that can be configured through a kubeadp object can be configured in the console, but in a more coherent and friendlier way.

- **Complete.** Every field of every kubeadp object has a control in the console. A field without one is a defect, not a limitation. The coverage test in `ui/src/forms` compares the forms with the CRD schemas and lists what is missing.
- **Coherent.** The console follows what a person wants to do, not the structure of the YAML. Settings that belong together are edited together, on the page of the object they affect. Related objects are linked in both directions.
- **Friendly.** Words instead of field names, choices instead of free text, sensible defaults, checks before saving, and errors that say what to do. The console states when a change takes effect and whether something restarts.
- **Same rules.** The console has no powers of its own. It writes the same objects as `kubectl`, and the API server and the admission rules decide in both cases. A change made with one is visible in the other.
- **Raw view as an addition.** The YAML of an object can always be seen and edited, but it is never the only way to change a field.
- **Honest.** What the user may not change is shown read-only with the reason. State shown in the console comes from the object's status.
