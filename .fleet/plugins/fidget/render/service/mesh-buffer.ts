import { VERTEX_LAYOUT, type MeshData } from "../../mesh/model/mesh-data";
import { SCENE_ATTRIBUTES } from "../shader/scene-shader";

/** A mesh on the graphics card, ready to be drawn. */
export class MeshBuffer {
  // ===========================================
  // Fields
  // ===========================================

  private readonly gl: WebGL2RenderingContext;
  private readonly array: WebGLVertexArrayObject;
  private readonly vertices: WebGLBuffer;
  private readonly indices: WebGLBuffer;
  private readonly count: number;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param gl - The context to keep it in.
   * @param mesh - The triangles.
   */
  constructor(gl: WebGL2RenderingContext, mesh: MeshData) {
    this.gl = gl;
    this.count = mesh.indices.length;
    this.array = gl.createVertexArray();
    this.vertices = gl.createBuffer();
    this.indices = gl.createBuffer();
    gl.bindVertexArray(this.array);
    gl.bindBuffer(gl.ARRAY_BUFFER, this.vertices);
    gl.bufferData(gl.ARRAY_BUFFER, mesh.vertices, gl.STATIC_DRAW);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, this.indices);
    gl.bufferData(gl.ELEMENT_ARRAY_BUFFER, mesh.indices, gl.STATIC_DRAW);
    const bytes = Float32Array.BYTES_PER_ELEMENT;
    for (const part of ["position", "normal", "tangent", "material"] as const) {
      gl.enableVertexAttribArray(SCENE_ATTRIBUTES[part]);
      gl.vertexAttribPointer(SCENE_ATTRIBUTES[part], VERTEX_LAYOUT[part].size, gl.FLOAT, false, VERTEX_LAYOUT.stride * bytes, VERTEX_LAYOUT[part].offset * bytes);
    }
    gl.bindVertexArray(null);
  }

  // ===========================================
  // Public methods
  // ===========================================

  /** Draws its triangles with the program in use. */
  draw(): void {
    const gl = this.gl;
    gl.bindVertexArray(this.array);
    gl.drawElements(gl.TRIANGLES, this.count, gl.UNSIGNED_INT, 0);
  }

  /** Gives its memory back. */
  dispose(): void {
    const gl = this.gl;
    gl.deleteVertexArray(this.array);
    gl.deleteBuffer(this.vertices);
    gl.deleteBuffer(this.indices);
  }
}
