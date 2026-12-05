import type { MeshData, SurfacePoint } from "../model/mesh-data";

/** Collects vertices and triangles and makes a {@link MeshData} of them. */
export class MeshBuilder {
  // ===========================================
  // Fields
  // ===========================================

  private readonly vertices: number[] = [];
  private readonly indices: number[] = [];
  private count = 0;

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * Adds a vertex.
   *
   * @param point - Where it is and how the surface is there.
   * @param material - The number of the material it is made of.
   * @returns The vertex's number, for {@link addTriangle}.
   */
  addVertex(point: SurfacePoint, material: number): number {
    this.vertices.push(...point.position, ...point.normal, ...point.tangent, material);
    return this.count++;
  }

  /**
   * Adds a triangle.
   *
   * @param a - Its first vertex.
   * @param b - The next one, counter-clockwise seen from outside.
   * @param c - The last one.
   */
  addTriangle(a: number, b: number, c: number): void {
    this.indices.push(a, b, c);
  }

  /**
   * Adds a band between two closed loops of points, such as two heights of a
   * wall.
   *
   * ```
   *   upper   u0 ── u1 ── u2 ── …        the loops run counter-clockwise
   *           │  ╱  │  ╱  │              seen from above, and the band
   *   lower   l0 ── l1 ── l2 ── …        faces outwards
   * ```
   *
   * @param lower - The loop the band starts at.
   * @param upper - The loop it ends at, with as many points.
   * @param material - The number of the material it is made of.
   */
  addBand(lower: readonly SurfacePoint[], upper: readonly SurfacePoint[], material: number): void {
    const n = lower.length;
    const first = this.count;
    for (const point of lower) this.addVertex(point, material);
    for (const point of upper) this.addVertex(point, material);
    for (let i = 0; i < n; i++) {
      const next = (i + 1) % n;
      this.addTriangle(first + i, first + next, first + n + next);
      this.addTriangle(first + i, first + n + next, first + n + i);
    }
  }

  /**
   * Makes the mesh of what was added.
   *
   * @returns The mesh.
   */
  build(): MeshData {
    return { vertices: new Float32Array(this.vertices), indices: new Uint32Array(this.indices) };
  }
}
