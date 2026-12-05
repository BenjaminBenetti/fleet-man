import type { Vec3 } from "../../render/math/vec3";

/**
 * How one vertex is laid out in {@link MeshData.vertices}:
 *
 * ```
 *  0        3        6         9         10
 *  ├────────┼────────┼─────────┼─────────┤
 *  │position│ normal │ tangent │material │
 *  └────────┴────────┴─────────┴─────────┘
 * ```
 */
export const VERTEX_LAYOUT = {
  /** Numbers per vertex. */
  stride: 10,
  position: { offset: 0, size: 3 },
  normal: { offset: 3, size: 3 },
  tangent: { offset: 6, size: 3 },
  material: { offset: 9, size: 1 },
} as const;

/** Triangles that are ready to be drawn. */
export interface MeshData {
  /** The vertices, interleaved as {@link VERTEX_LAYOUT} says. */
  vertices: Float32Array;
  /** Three vertex numbers for every triangle, counter-clockwise seen from outside. */
  indices: Uint32Array;
}

/** One point of a surface. */
export interface SurfacePoint {
  position: Vec3;
  /** The direction the surface faces, of length 1. */
  normal: Vec3;
  /** The direction of the surface's grain, of length 1: where a brushed metal's lines run. */
  tangent: Vec3;
}
