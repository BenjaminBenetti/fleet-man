/** Covers the whole picture with one triangle, from the vertex's number alone. */
export const PRESENT_VERTEX = /* glsl */ `#version 300 es
precision highp float;

void main() {
  vec2 corner = vec2(float((gl_VertexID << 1) & 2), float(gl_VertexID & 2));
  gl_Position = vec4(corner * 2.0 - 1.0, 0.0, 1.0);
}
`;

/**
 * Copies a picture, pixel for pixel. With `uEncode` it also makes screen
 * colours of linear light: very bright light is bent down softly below white,
 * and the result is given the screen's curve.
 *
 * ```
 *   out ▲        ________  white
 *       │      ╱‾
 *       │    ╱   ◄─ the shoulder starts here
 *       │  ╱
 *       └─────────────────► light
 * ```
 */
export const PRESENT_FRAGMENT = /* glsl */ `#version 300 es
precision highp float;

uniform sampler2D uSource;
uniform float uEncode;

out vec4 outColor;

// As it is up to the knee, then bending towards 1 without ever reaching it.
vec3 shoulder(vec3 light) {
  const float knee = 0.72;
  vec3 over = max(light - knee, 0.0);
  return min(light, vec3(knee)) + (1.0 - knee) * over / (over + (1.0 - knee));
}

// The sRGB curve.
vec3 encode(vec3 light) {
  vec3 low = light * 12.92;
  vec3 high = 1.055 * pow(max(light, vec3(0.0)), vec3(1.0 / 2.4)) - 0.055;
  return mix(low, high, step(vec3(0.0031308), light));
}

// A little noise, which hides the steps of smooth gradients.
float grain(vec2 pixel) {
  return fract(sin(dot(pixel, vec2(12.9898, 78.233))) * 43758.5453) - 0.5;
}

void main() {
  vec4 source = texelFetch(uSource, ivec2(gl_FragCoord.xy), 0);
  if (uEncode < 0.5) {
    outColor = source;
    return;
  }
  // The light is premultiplied by coverage: take that out before bending it.
  float coverage = clamp(source.a, 0.0, 1.0);
  vec3 light = coverage > 0.0001 ? max(source.rgb, 0.0) / coverage : vec3(0.0);
  vec3 color = encode(shoulder(light)) + grain(gl_FragCoord.xy) / 255.0;
  outColor = vec4(clamp(color, 0.0, 1.0) * coverage, coverage);
}
`;
