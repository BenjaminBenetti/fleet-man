import { VERTEX_LAYOUT } from "../../mesh/model/mesh-data";
import { MATERIAL_COUNT } from "../../spinner/model/material";

/** Where the vertex shader takes a vertex's parts from. */
export const SCENE_ATTRIBUTES = { position: 0, normal: 1, tangent: 2, material: 3 } as const;

/** Moves the spinner's vertices into the picture. */
export const SCENE_VERTEX = /* glsl */ `#version 300 es
precision highp float;

layout(location = ${SCENE_ATTRIBUTES.position}) in vec3 aPosition;
layout(location = ${SCENE_ATTRIBUTES.normal}) in vec3 aNormal;
layout(location = ${SCENE_ATTRIBUTES.tangent}) in vec3 aTangent;
layout(location = ${SCENE_ATTRIBUTES.material}) in float aMaterial;

uniform mat4 uModel;
uniform mat4 uViewProjection;

// Taken inside the triangle: at a silhouette a pixel's middle may lie outside
// it, and a normal stretched to there glints where nothing should.
centroid out vec3 vPosition;
centroid out vec3 vNormal;
centroid out vec3 vTangent;
flat out int vMaterial;

void main() {
  vec4 world = uModel * vec4(aPosition, 1.0);
  vPosition = world.xyz;
  // The model only turns and lifts, so its upper 3x3 takes directions along.
  vNormal = mat3(uModel) * aNormal;
  vTangent = mat3(uModel) * aTangent;
  vMaterial = int(aMaterial + 0.5);
  gl_Position = uViewProjection * world;
}
`;

/**
 * Lights the spinner as in a photo studio: a bright room above, the table
 * below, and lamps behind diffusers whose reflections run along the rounded
 * edges.
 *
 * ```
 *                top (large, soft)
 *            ╲        ▼         rim (a strip, behind)
 *       key   ╲   ┌───────┐   ╱
 *    (front    ╲  │spinner│  ╱        fill (right, low)
 *      left)      └───────┘        ◄──
 *   ══════════════ table ══════════════
 * ```
 *
 * It writes linear light, premultiplied by coverage; the presenter makes
 * screen colours of it.
 */
export const SCENE_FRAGMENT = /* glsl */ `#version 300 es
precision highp float;
precision highp int;

centroid in vec3 vPosition;
centroid in vec3 vNormal;
centroid in vec3 vTangent;
flat in int vMaterial;

uniform vec3 uEye;
uniform vec3 uAlbedo[${MATERIAL_COUNT}];
// x: metallic, y: roughness, z: brushed
uniform vec3 uSurface[${MATERIAL_COUNT}];
uniform vec3 uSky;
uniform vec3 uGround;
uniform float uAmbient;
uniform float uLamps;

out vec4 outColor;

const vec3 KEY = normalize(vec3(-0.50, 0.62, 0.60));
const vec3 FILL = normalize(vec3(0.85, 0.30, 0.30));
const vec3 RIM = normalize(vec3(0.15, 0.42, -0.90));
const vec3 TOP = normalize(vec3(-0.12, 0.90, -0.42));
const vec3 KEY_COLOR = vec3(1.00, 0.96, 0.90);
const vec3 FILL_COLOR = vec3(0.78, 0.87, 1.00);
const vec3 RIM_COLOR = vec3(1.00, 1.00, 1.00);
const vec3 TOP_COLOR = vec3(1.00, 0.99, 0.97);

// How much of a lamp a direction sees: a rectangle behind a diffuser, whose
// edges soften as the surface gets rougher.
float lamp(vec3 direction, vec3 axis, vec2 halfSize, float blur) {
  float facing = dot(direction, axis);
  if (facing <= 0.05) return 0.0;
  vec3 right = normalize(cross(vec3(0.0, 1.0, 0.0), axis));
  vec3 up = cross(axis, right);
  vec2 p = vec2(dot(direction, right), dot(direction, up)) / facing;
  vec2 inside = 1.0 - smoothstep(halfSize - blur, halfSize + blur, abs(p));
  // A blurred lamp is larger and so dimmer.
  vec2 spread = halfSize / (halfSize + blur * 0.5);
  return inside.x * inside.y * spread.x * spread.y;
}

// The light that comes from a direction, as a surface of some roughness sees
// it. The top lamp is a glow that fades over the ceiling, so that a flat
// mirror shows a gradient and not one flat white.
vec3 surroundings(vec3 direction, float roughness) {
  float blur = 0.03 + roughness * 0.9;
  float height = smoothstep(-0.25 - roughness, 0.55 + roughness, direction.y);
  float glow = pow(max(dot(direction, TOP), 0.0), mix(9.0, 1.5, roughness));
  vec3 light = mix(uGround, uSky * (0.26 + 0.66 * glow), height) * uAmbient;
  light += KEY_COLOR * uLamps * 6.0 * lamp(direction, KEY, vec2(0.50, 0.30), blur);
  light += FILL_COLOR * uLamps * 2.0 * lamp(direction, FILL, vec2(0.22, 0.60), blur);
  light += RIM_COLOR * uLamps * 5.0 * lamp(direction, RIM, vec2(1.10, 0.14), blur);
  return light;
}

// The light that falls on a matt surface facing a direction.
vec3 irradiance(vec3 normal) {
  vec3 light = mix(uGround, uSky, normal.y * 0.5 + 0.5) * uAmbient;
  light += KEY_COLOR * uLamps * 0.26 * max(dot(normal, KEY), 0.0);
  light += FILL_COLOR * uLamps * 0.07 * max(dot(normal, FILL), 0.0);
  light += RIM_COLOR * uLamps * 0.08 * max(dot(normal, RIM), 0.0);
  light += TOP_COLOR * uLamps * 0.15 * max(dot(normal, TOP), 0.0);
  return light;
}

// The streak a lamp leaves on metal that was turned on a lathe: bright where
// the fine grooves run at right angles to the mirror direction.
vec3 streak(vec3 toLamp, vec3 color, vec3 normal, vec3 toEye, vec3 grain) {
  vec3 halfway = normalize(toLamp + toEye);
  float along = dot(grain, halfway);
  float across = sqrt(max(1.0 - along * along, 0.0));
  return color * pow(across, 70.0) * pow(max(dot(normal, halfway), 0.0), 5.0) * max(dot(normal, toLamp), 0.0);
}

void main() {
  vec3 normal = normalize(vNormal);
  vec3 toEye = normalize(uEye - vPosition);
  vec3 albedo = uAlbedo[vMaterial];
  float metallic = uSurface[vMaterial].x;
  float roughness = uSurface[vMaterial].y;
  float brushed = uSurface[vMaterial].z;

  float facing = clamp(dot(normal, toEye), 0.0, 1.0);
  vec3 mirrored = reflect(-toEye, normal);
  vec3 base = mix(vec3(0.06), albedo, metallic);
  vec3 fresnel = base + (1.0 - base) * pow(1.0 - facing, 5.0) * (1.0 - roughness * 0.75);

  vec3 color = albedo * (1.0 - metallic) * irradiance(normal);
  color += fresnel * surroundings(mirrored, roughness);
  if (brushed > 0.0) {
    vec3 grain = normalize(vTangent);
    vec3 streaks = streak(KEY, KEY_COLOR * 6.0, normal, toEye, grain) + streak(RIM, RIM_COLOR * 4.0, normal, toEye, grain);
    color += base * streaks * uLamps * brushed;
  }
  outColor = vec4(color, 1.0);
}
`;
