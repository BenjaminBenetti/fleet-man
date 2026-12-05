/** A picture that can be drawn into and read from. */
interface Canvas {
  framebuffer: WebGLFramebuffer;
  texture: WebGLTexture;
}

/** The most samples a pixel of the scene is made of. */
const SMOOTHING = 4;

/**
 * The pictures a frame is made in, before it reaches the screen:
 *
 * ```
 *   scene ──resolve──► resolved ──(blend 1/n)──► accumulated
 *   smoothed edges,     plain         the average of the frame's
 *   with depth          pixels        n pictures: its motion blur
 * ```
 *
 * They hold light, not screen colours, and more of it than a screen can
 * show: 16-bit floats where the graphics card can draw to them, else 8 bits.
 */
export class RenderTargets {
  // ===========================================
  // Fields
  // ===========================================

  private readonly gl: WebGL2RenderingContext;
  private format: number;
  private samples = 0;
  private width = 0;
  private height = 0;
  private scene: { framebuffer: WebGLFramebuffer; color: WebGLRenderbuffer; depth: WebGLRenderbuffer } | undefined;
  private resolvedCanvas: Canvas | undefined;
  private accumulatedCanvas: Canvas | undefined;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param gl - The context to make them in.
   */
  constructor(gl: WebGL2RenderingContext) {
    this.gl = gl;
    this.format = gl.getExtension("EXT_color_buffer_float") ? gl.RGBA16F : gl.RGBA8;
  }

  // ===========================================
  // State
  // ===========================================

  /** The scene with its edges smoothed, as a texture. */
  get resolved(): WebGLTexture | null {
    return this.resolvedCanvas?.texture ?? null;
  }

  /** The average of the pictures laid over each other, as a texture. */
  get accumulated(): WebGLTexture | null {
    return this.accumulatedCanvas?.texture ?? null;
  }

  // ===========================================
  // Public methods
  // ===========================================

  /**
   * Makes them of a size, anew when it changed.
   *
   * @param width - The width in pixels.
   * @param height - The height in pixels.
   * @throws When the graphics card can draw to none of the formats.
   */
  resize(width: number, height: number): void {
    if (width === this.width && height === this.height && this.scene) return;
    this.width = width;
    this.height = height;
    this.release();
    if (this.allocate()) return;
    if (this.format !== this.gl.RGBA8) {
      // Floats that cannot be drawn to after all: plain bytes always can.
      this.release();
      this.format = this.gl.RGBA8;
      if (this.allocate()) return;
    }
    if (!this.gl.isContextLost()) throw new Error("The graphics card cannot draw to an off-screen picture");
  }

  /** Makes the scene the picture that is drawn into. */
  bindScene(): void {
    this.gl.bindFramebuffer(this.gl.FRAMEBUFFER, this.scene?.framebuffer ?? null);
  }

  /** Copies the scene into {@link resolved}, which smooths its edges. */
  resolveScene(): void {
    const gl = this.gl;
    if (!this.scene || !this.resolvedCanvas) return;
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, this.scene.framebuffer);
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, this.resolvedCanvas.framebuffer);
    gl.blitFramebuffer(0, 0, this.width, this.height, 0, 0, this.width, this.height, gl.COLOR_BUFFER_BIT, gl.NEAREST);
  }

  /** Makes {@link accumulated} the picture that is drawn into. */
  bindAccumulated(): void {
    this.gl.bindFramebuffer(this.gl.FRAMEBUFFER, this.accumulatedCanvas?.framebuffer ?? null);
  }

  /** Makes the screen the picture that is drawn into. */
  bindScreen(): void {
    this.gl.bindFramebuffer(this.gl.FRAMEBUFFER, null);
  }

  /** Gives their memory back. */
  dispose(): void {
    this.release();
  }

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * Makes the three pictures in the format chosen.
   *
   * @returns Whether the graphics card can draw to all of them.
   */
  private allocate(): boolean {
    const gl = this.gl;
    const offered = gl.getInternalformatParameter(gl.RENDERBUFFER, this.format, gl.SAMPLES) as Int32Array | null;
    this.samples = Math.min(SMOOTHING, offered?.length ? Math.max(...offered) : 0);

    const framebuffer = gl.createFramebuffer();
    const color = gl.createRenderbuffer();
    const depth = gl.createRenderbuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, framebuffer);
    gl.bindRenderbuffer(gl.RENDERBUFFER, color);
    gl.renderbufferStorageMultisample(gl.RENDERBUFFER, this.samples, this.format, this.width, this.height);
    gl.framebufferRenderbuffer(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.RENDERBUFFER, color);
    gl.bindRenderbuffer(gl.RENDERBUFFER, depth);
    gl.renderbufferStorageMultisample(gl.RENDERBUFFER, this.samples, gl.DEPTH_COMPONENT24, this.width, this.height);
    gl.framebufferRenderbuffer(gl.FRAMEBUFFER, gl.DEPTH_ATTACHMENT, gl.RENDERBUFFER, depth);
    this.scene = { framebuffer, color, depth };
    let complete = gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE;

    this.resolvedCanvas = this.canvas();
    complete &&= gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE;
    this.accumulatedCanvas = this.canvas();
    complete &&= gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE;

    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.bindRenderbuffer(gl.RENDERBUFFER, null);
    return complete;
  }

  /**
   * Makes a picture with a texture behind it, and leaves it bound.
   *
   * @returns The picture.
   */
  private canvas(): Canvas {
    const gl = this.gl;
    const texture = gl.createTexture();
    gl.bindTexture(gl.TEXTURE_2D, texture);
    gl.texStorage2D(gl.TEXTURE_2D, 1, this.format, this.width, this.height);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    const framebuffer = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, framebuffer);
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, texture, 0);
    gl.bindTexture(gl.TEXTURE_2D, null);
    return { framebuffer, texture };
  }

  /** Gives back the pictures there are. */
  private release(): void {
    const gl = this.gl;
    if (this.scene) {
      gl.deleteFramebuffer(this.scene.framebuffer);
      gl.deleteRenderbuffer(this.scene.color);
      gl.deleteRenderbuffer(this.scene.depth);
    }
    for (const canvas of [this.resolvedCanvas, this.accumulatedCanvas]) {
      if (!canvas) continue;
      gl.deleteFramebuffer(canvas.framebuffer);
      gl.deleteTexture(canvas.texture);
    }
    this.scene = undefined;
    this.resolvedCanvas = undefined;
    this.accumulatedCanvas = undefined;
  }
}
