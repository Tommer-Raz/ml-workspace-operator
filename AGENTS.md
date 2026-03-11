# AI Agent Instructions: ML Workspace Operator

This project is a Kubernetes Operator built with **Operator SDK** and **Controller-runtime**. It manages high-performance ML Workspaces with automated idling and resource-based reaping.

## 🏗️ The Architectural "Waterfall"
To avoid race conditions and `Conflict Error (409)`, all logic in `workspace_controller.go` must follow this strict sequential flow:

1. **Initialization:** Ensure `LastActivityTime` and initial `Status` fields exist.
2. **Infrastructure:** Ensure `Service` and `Deployment` (and eventually `PVC`) exist. If not, Create and **RETURN**.
3. **The Resurrectionist:** Intercept `Active: true` + `Phase: Idled` to reset the timer and phase **BEFORE** the Reaper sees it.
4. **The Watcher (Metrics):** Poll Kubernetes Metrics Server. If CPU/RAM usage > threshold, reset `LastActivityTime`.
5. **The Reaper:** If `now - LastActivityTime > MaxIdleTime`, set `Spec.Active = false` and **RETURN**.
6. **The Enforcer:** Scale Deployment replicas (1 or 0) to match `Spec.Active`.
7. **The Sentry:** Update `Status.Phase` and `Status.URL` based on actual cluster state.

## ⚠️ Critical Coding Rules
- **Atomic Updates:** Always `return ctrl.Result{}, err` immediately after any `r.Update()` or `r.Create()` call.
- **Status Patching:** Prefer `r.Status().Update()` for Phase changes to ensure the state machine progresses.
- **Loop Breaking:** When resetting the timer in the "Resurrectionist" block, you **MUST** change the `Phase` to something other than `Idled` to prevent an infinite loop.
- **No Manual Requeuing:** Use `ctrl.Result{RequeueAfter: time.Minute}` at the very end of the function only if the workspace is `Active`.

## 📊 State Definitions
| Phase | Meaning |
| :--- | :--- |
| **Pending** | Deployment is scaling up or container is pulling. |
| **Ready** | Pod is running and has `AvailableReplicas > 0`. |
| **Idled** | Spec.Active is false; Replicas are 0. |

## 🛠️ Tech Stack
- **Language:** Go (Golang)
- **API:** `computev1alpha1`
- **Metrics:** `k8s.io/metrics/pkg/client/clientset/versioned`
- **Logic Style:** Idempotent State Reconciliation.
