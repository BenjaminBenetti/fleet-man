// Feature manifests: a library of Markdown documents that each describe a
// feature's desired state. Reconciling one runs its fleet's workflow with the
// manifest ({ name, body }) as the trigger payload, now or any time later.
import "./style.css";

export { FeatureManifestsPane as default } from "./app/component/feature-manifests-pane";