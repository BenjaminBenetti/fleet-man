import { cross, dot, normalize, subtract, type Vec3 } from "./vec3";

/** A 4×4 matrix in column-major order, as WebGL takes it. */
export type Mat4 = Float32Array;

/**
 * Multiplies two matrices.
 *
 * @param a - The matrix applied last.
 * @param b - The matrix applied first.
 * @returns `a × b`.
 */
export function multiply(a: Mat4, b: Mat4): Mat4 {
  const out = new Float32Array(16);
  for (let column = 0; column < 4; column++) {
    for (let row = 0; row < 4; row++) {
      let sum = 0;
      for (let k = 0; k < 4; k++) sum += a[k * 4 + row]! * b[column * 4 + k]!;
      out[column * 4 + row] = sum;
    }
  }
  return out;
}

/**
 * A perspective projection with OpenGL's clip space.
 *
 * @param fovY - The vertical field of view, in radians.
 * @param aspect - Width over height of the picture.
 * @param near - The distance of the near plane.
 * @param far - The distance of the far plane.
 * @returns The projection matrix.
 */
export function perspective(fovY: number, aspect: number, near: number, far: number): Mat4 {
  const f = 1 / Math.tan(fovY / 2);
  const out = new Float32Array(16);
  out[0] = f / aspect;
  out[5] = f;
  out[10] = (far + near) / (near - far);
  out[11] = -1;
  out[14] = (2 * far * near) / (near - far);
  return out;
}

/**
 * A view matrix of a camera that looks at a point.
 *
 * @param eye - Where the camera is.
 * @param target - What it looks at.
 * @param up - The direction that is up in the picture.
 * @returns The view matrix.
 */
export function lookAt(eye: Vec3, target: Vec3, up: Vec3): Mat4 {
  const forward = normalize(subtract(target, eye));
  const right = normalize(cross(forward, up));
  const above = cross(right, forward);
  return new Float32Array([
    right[0], above[0], -forward[0], 0,
    right[1], above[1], -forward[1], 0,
    right[2], above[2], -forward[2], 0,
    -dot(right, eye), -dot(above, eye), dot(forward, eye), 1,
  ]);
}

/**
 * A turn about the vertical axis, followed by a lift along it.
 *
 * Seen from above, a positive angle turns counter-clockwise.
 *
 * @param angle - The turn, in radians.
 * @param lift - How far to move up afterwards.
 * @returns The model matrix.
 */
export function spinAboutY(angle: number, lift: number): Mat4 {
  const c = Math.cos(angle);
  const s = Math.sin(angle);
  return new Float32Array([
    c, 0, -s, 0,
    0, 1, 0, 0,
    s, 0, c, 0,
    0, lift, 0, 1,
  ]);
}
