import { firstLayout } from "./density";
import type { Scene } from "./prepare";

self.onmessage = ({ data }: MessageEvent<{ scene: Scene; w: number; h: number }>) => {
  self.postMessage(firstLayout(data.scene, data.w, data.h));
};
