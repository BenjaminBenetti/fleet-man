/** A vertex and a fragment shader, compiled and linked. */
export class ShaderProgram {
  // ===========================================
  // Fields
  // ===========================================

  private readonly gl: WebGL2RenderingContext;
  private readonly program: WebGLProgram;
  private readonly uniforms = new Map<string, WebGLUniformLocation | null>();

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param gl - The context to make it in.
   * @param name - What to call it when it does not compile.
   * @param vertexSource - The vertex shader's GLSL.
   * @param fragmentSource - The fragment shader's GLSL.
   * @throws When a shader does not compile or the two do not link.
   */
  constructor(gl: WebGL2RenderingContext, name: string, vertexSource: string, fragmentSource: string) {
    this.gl = gl;
    const vertex = this.compile(gl.VERTEX_SHADER, `${name} vertex shader`, vertexSource);
    const fragment = this.compile(gl.FRAGMENT_SHADER, `${name} fragment shader`, fragmentSource);
    const program = gl.createProgram();
    gl.attachShader(program, vertex);
    gl.attachShader(program, fragment);
    gl.linkProgram(program);
    // Once linked, the program no longer needs the two.
    gl.deleteShader(vertex);
    gl.deleteShader(fragment);
    if (!gl.getProgramParameter(program, gl.LINK_STATUS) && !gl.isContextLost()) {
      const log = gl.getProgramInfoLog(program);
      gl.deleteProgram(program);
      throw new Error(`The ${name} shaders do not link: ${log}`);
    }
    this.program = program;
  }

  // ===========================================
  // Public methods
  // ===========================================

  /** Makes it the program that draws. */
  use(): void {
    this.gl.useProgram(this.program);
  }

  /**
   * Where one of its uniforms is.
   *
   * @param name - The uniform's name in the GLSL.
   * @returns Its location; null for one the shaders do not use, which setting does no harm to.
   */
  uniform(name: string): WebGLUniformLocation | null {
    let location = this.uniforms.get(name);
    if (location === undefined) {
      location = this.gl.getUniformLocation(this.program, name);
      this.uniforms.set(name, location);
    }
    return location;
  }

  /** Gives the program back. */
  dispose(): void {
    this.gl.deleteProgram(this.program);
  }

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * Compiles one shader.
   *
   * @param type - `VERTEX_SHADER` or `FRAGMENT_SHADER`.
   * @param name - What to call it when it does not compile.
   * @param source - Its GLSL.
   * @returns The shader.
   * @throws When it does not compile.
   */
  private compile(type: number, name: string, source: string): WebGLShader {
    const gl = this.gl;
    const shader = gl.createShader(type);
    if (!shader) throw new Error(`The ${name} could not be made`);
    gl.shaderSource(shader, source);
    gl.compileShader(shader);
    if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS) && !gl.isContextLost()) {
      const log = gl.getShaderInfoLog(shader);
      gl.deleteShader(shader);
      throw new Error(`The ${name} does not compile: ${log}`);
    }
    return shader;
  }
}
