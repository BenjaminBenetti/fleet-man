import type { SpinnerGeometry } from "../../spinner/service/spinner-geometry-factory";
import { spinAboutY } from "../math/mat4";
import type { RenderFrame } from "../model/render-frame";
import { PRESENT_FRAGMENT, PRESENT_VERTEX } from "../shader/present-shader";
import { SCENE_FRAGMENT, SCENE_VERTEX } from "../shader/scene-shader";
import { SHADOW_FRAGMENT, SHADOW_VERTEX } from "../shader/shadow-shader";
import { MeshBuffer } from "./mesh-buffer";
import { RenderTargets } from "./render-targets";
import { ShaderProgram } from "./shader-program";
import type { SpinnerRenderer } from "./spinner-renderer";

/** How far the soft shadow is pushed away from the key lamp, in mm for a mm of height. */
const SHADOW_SLANT: readonly [number, number] = [0.42, -0.5];

/**
 * Draws the spinner with WebGL 2.
 *
 * A frame is made of one picture for every angle of the rotor it is given.
 * Each is drawn off screen and, when there are several, averaged with those
 * before it, which blurs what moves. Some of the frame before may be left in
 * that average, which smooths a blur made of few pictures. The result is
 * then made into screen colours.
 *
 * ```
 *   for every rotor angle:
 *     scene:  clear → shadow on the table → rotor → caps
 *     scene ──resolve──► resolved ──average──► accumulated ◄─┐ kept from
 *   screen ◄──present── accumulated ─────────────────────────┘ frame to frame
 *                       (or resolved, of a single picture)
 * ```
 */
export class WebGlSpinnerRenderer implements SpinnerRenderer {
  // ===========================================
  // Fields
  // ===========================================

  private readonly gl: WebGL2RenderingContext;
  private readonly scene: ShaderProgram;
  private readonly shadow: ShaderProgram;
  private readonly present: ShaderProgram;
  private readonly targets: RenderTargets;
  /** Without vertices: for what a vertex shader makes from the vertex's number. */
  private readonly bare: WebGLVertexArrayObject;
  private rotor: MeshBuffer | undefined;
  private stator: MeshBuffer | undefined;
  private width = 0;
  private height = 0;
  /** How many frames in a row {@link RenderTargets.accumulated} has taken in, up to now. */
  private remembered = 0;

  // ===========================================
  // Construction
  // ===========================================

  /**
   * @param canvas - The element to draw on.
   * @throws When there is no WebGL 2, or the shaders do not compile.
   */
  constructor(canvas: HTMLCanvasElement) {
    const gl = canvas.getContext("webgl2", { alpha: true, premultipliedAlpha: true, antialias: false, depth: false, stencil: false });
    if (!gl) throw new Error("This window cannot draw in 3D: there is no WebGL 2.");
    this.gl = gl;
    this.scene = new ShaderProgram(gl, "scene", SCENE_VERTEX, SCENE_FRAGMENT);
    this.shadow = new ShaderProgram(gl, "shadow", SHADOW_VERTEX, SHADOW_FRAGMENT);
    this.present = new ShaderProgram(gl, "present", PRESENT_VERTEX, PRESENT_FRAGMENT);
    this.targets = new RenderTargets(gl);
    this.bare = gl.createVertexArray();
  }

  // ===========================================
  // SpinnerRenderer
  // ===========================================

  /** @inheritdoc */
  setGeometry(geometry: SpinnerGeometry): void {
    this.rotor?.dispose();
    this.stator?.dispose();
    this.rotor = new MeshBuffer(this.gl, geometry.rotor);
    this.stator = new MeshBuffer(this.gl, geometry.stator);
  }

  /** @inheritdoc */
  resize(width: number, height: number): void {
    this.width = Math.max(0, Math.floor(width));
    this.height = Math.max(0, Math.floor(height));
    if (this.width > 0 && this.height > 0) this.targets.resize(this.width, this.height);
    this.remembered = 0;
  }

  /** @inheritdoc */
  render(frame: RenderFrame): void {
    const gl = this.gl;
    if (gl.isContextLost() || this.width === 0 || this.height === 0 || !this.rotor || !this.stator) return;
    const angles = frame.rotorAngles;
    // The first frames after a fresh start count alike: n frames are kept at
    // n/(n+1) at most, or the very first would weigh too much for too long.
    const kept = frame.persistence > 0 ? Math.max(0, Math.min(frame.persistence, this.remembered / (this.remembered + 1))) : 0;
    if (kept === 0) this.remembered = 0;
    const blurred = angles.length > 1 || kept > 0;
    gl.viewport(0, 0, this.width, this.height);
    angles.forEach((angle, nth) => {
      this.targets.bindScene();
      gl.depthMask(true);
      gl.clearColor(0, 0, 0, 0);
      gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
      this.drawShadow(frame, angle);
      this.drawSpinner(frame, angle);
      this.targets.resolveScene();
      if (blurred) this.accumulate(nth, angles.length, kept);
    });
    this.remembered = blurred ? this.remembered + 1 : 0;
    this.targets.bindScreen();
    gl.disable(gl.BLEND);
    this.copy(blurred ? this.targets.accumulated : this.targets.resolved, true);
  }

  /** @inheritdoc */
  dispose(): void {
    this.rotor?.dispose();
    this.stator?.dispose();
    this.scene.dispose();
    this.shadow.dispose();
    this.present.dispose();
    this.targets.dispose();
    this.gl.deleteVertexArray(this.bare);
  }

  // ===========================================
  // Private methods
  // ===========================================

  /**
   * Draws the shadow that the spinner throws on the table.
   *
   * @param frame - The frame.
   * @param angle - The rotor's angle, in radians.
   */
  private drawShadow(frame: RenderFrame, angle: number): void {
    const gl = this.gl;
    const { shadow, appearance, lift } = frame;
    gl.disable(gl.DEPTH_TEST);
    gl.disable(gl.CULL_FACE);
    gl.depthMask(false);
    gl.enable(gl.BLEND);
    gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
    this.shadow.use();
    gl.uniformMatrix4fv(this.shadow.uniform("uViewProjection"), false, frame.viewProjection);
    gl.uniform1i(this.shadow.uniform("uArms"), shadow.arms);
    gl.uniform1f(this.shadow.uniform("uLobeDistance"), shadow.lobeDistance);
    gl.uniform1f(this.shadow.uniform("uLobeRadius"), shadow.lobeRadius);
    gl.uniform1f(this.shadow.uniform("uWaistRadius"), shadow.waistRadius);
    gl.uniform1f(this.shadow.uniform("uBoreRadius"), shadow.boreRadius);
    gl.uniform1f(this.shadow.uniform("uExtent"), shadow.extent);
    gl.uniform1f(this.shadow.uniform("uStrength"), appearance.shadow);
    gl.uniform2f(this.shadow.uniform("uTurn"), Math.cos(angle), Math.sin(angle));
    gl.uniform2f(this.shadow.uniform("uOffset"), SHADOW_SLANT[0] * lift, SHADOW_SLANT[1] * lift);
    gl.bindVertexArray(this.bare);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
  }

  /**
   * Draws the rotor at an angle, and the caps that do not turn.
   *
   * @param frame - The frame.
   * @param angle - The rotor's angle, in radians.
   */
  private drawSpinner(frame: RenderFrame, angle: number): void {
    const gl = this.gl;
    const { appearance } = frame;
    gl.enable(gl.DEPTH_TEST);
    gl.depthFunc(gl.LESS);
    gl.depthMask(true);
    gl.enable(gl.CULL_FACE);
    gl.cullFace(gl.BACK);
    gl.disable(gl.BLEND);
    this.scene.use();
    gl.uniformMatrix4fv(this.scene.uniform("uViewProjection"), false, frame.viewProjection);
    gl.uniform3fv(this.scene.uniform("uEye"), frame.eye);
    gl.uniform3fv(this.scene.uniform("uAlbedo"), appearance.materials.flatMap((m) => [...m.albedo]));
    gl.uniform3fv(this.scene.uniform("uSurface"), appearance.materials.flatMap((m) => [m.metallic, m.roughness, m.brushed]));
    gl.uniform3fv(this.scene.uniform("uSky"), appearance.sky);
    gl.uniform3fv(this.scene.uniform("uGround"), appearance.ground);
    gl.uniform1f(this.scene.uniform("uAmbient"), appearance.ambient);
    gl.uniform1f(this.scene.uniform("uLamps"), appearance.lamps);
    gl.uniformMatrix4fv(this.scene.uniform("uModel"), false, spinAboutY(angle, frame.lift));
    this.rotor?.draw();
    gl.uniformMatrix4fv(this.scene.uniform("uModel"), false, spinAboutY(0, frame.lift));
    this.stator?.draw();
  }

  /**
   * Averages the picture just drawn with those before it, and with what is
   * kept of the frame before.
   *
   * Every picture is laid over the average so far with a weight chosen so
   * that, after the last one, the frame before is left with the weight
   * `kept` and each of the frame's `count` pictures with an equal share of
   * the rest:
   *
   * ```
   *   weight of picture n = share / (kept + (n + 1) · share),   share = (1 - kept) / count
   * ```
   *
   * With nothing kept that is 1, 1/2, 1/3, …: the plain running average.
   *
   * @param nth - Which picture of the frame it is, counted from 0.
   * @param count - How many pictures the frame is made of.
   * @param kept - How much of the frame before is left in the end, from 0 to 1.
   */
  private accumulate(nth: number, count: number, kept: number): void {
    const gl = this.gl;
    const share = (1 - kept) / count;
    const weight = share / (kept + (nth + 1) * share);
    this.targets.bindAccumulated();
    if (weight >= 1) {
      gl.disable(gl.BLEND);
    } else {
      gl.enable(gl.BLEND);
      gl.blendColor(0, 0, 0, weight);
      gl.blendFunc(gl.CONSTANT_ALPHA, gl.ONE_MINUS_CONSTANT_ALPHA);
    }
    this.copy(this.targets.resolved, false);
  }

  /**
   * Copies a picture into the one that is bound.
   *
   * @param source - The picture to copy.
   * @param encode - Whether to make screen colours of its light.
   */
  private copy(source: WebGLTexture | null, encode: boolean): void {
    const gl = this.gl;
    gl.disable(gl.DEPTH_TEST);
    gl.disable(gl.CULL_FACE);
    gl.depthMask(false);
    this.present.use();
    gl.activeTexture(gl.TEXTURE0);
    gl.bindTexture(gl.TEXTURE_2D, source);
    gl.uniform1i(this.present.uniform("uSource"), 0);
    gl.uniform1f(this.present.uniform("uEncode"), encode ? 1 : 0);
    gl.bindVertexArray(this.bare);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    gl.bindTexture(gl.TEXTURE_2D, null);
  }
}
