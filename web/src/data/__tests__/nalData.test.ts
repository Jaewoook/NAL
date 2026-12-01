import { describe, expect, it } from 'vitest';
import {
  DIAGRAM_EDGES,
  DIAGRAM_NODES,
  findInspectableById,
  getFlowHighlightState,
  TRAFFIC_FLOWS,
} from '../architecture';
import { HARDWARE_NODES } from '../hardware';
import { GITHUB_REPO_URL, LAB_SERVICES, SITE_URL } from '../labServices';

describe('NAL static data integrity & privacy', () => {
  it('defines core architecture nodes without Aegis or omitted secondary tools', () => {
    const nodeIds = DIAGRAM_NODES.map((n) => n.id);
    expect(nodeIds).toEqual(['ingress', 'axis', 'atlas', 'nas']);
    const allCompIds = DIAGRAM_NODES.flatMap((n) => n.components.map((c) => c.id));
    expect(allCompIds).toContain('ai-gateway');
    expect(allCompIds).toContain('open-webui');
    expect(allCompIds).toContain('omlx');
    for (const omitted of [
      'aegis',
      'searxng',
      'portainer',
      'gerrit',
      'home-assistant',
      'guacamole',
      'vnc',
    ]) {
      expect(allCompIds).not.toContain(omitted);
    }
  });

  it('wires AI Gateway into the Local AI Inference flow to Atlas oMLX', () => {
    const state = getFlowHighlightState('ai');
    expect(state.activeNodeIds.has('axis')).toBe(true);
    expect(state.activeNodeIds.has('atlas')).toBe(true);
    expect(state.activeNodeIds.has('nas')).toBe(false);
    expect(state.activeComponentIds.has('ai-gateway')).toBe(true);
    expect(state.activeComponentIds.has('omlx')).toBe(true);
    expect(state.activeEdgeIds.has('edge-ai-inference')).toBe(true);
  });

  it('lists all 4 hardware nodes with README specs and Aegis decoupled from diagram', () => {
    expect(HARDWARE_NODES.map((h) => h.id)).toEqual(['axis', 'atlas', 'nas', 'aegis']);
    const nas = HARDWARE_NODES.find((h) => h.id === 'nas');
    expect(nas?.specs.memory).toContain('8GB ECC');
    const aegis = HARDWARE_NODES.find((h) => h.id === 'aegis');
    expect(aegis).toBeDefined();
    expect(aegis?.diagramNodeId).toBeUndefined();
  });

  it('exposes only public Lab Services and required links', () => {
    expect(SITE_URL).toBe('https://nal.jaewook.dev');
    expect(GITHUB_REPO_URL).toBe('https://github.com/Jaewoook/NAL');
    expect(LAB_SERVICES.map((s) => s.url)).toEqual([
      'https://homebrew-nal.jaewook.dev',
      'https://draw-docs.jaewook.dev',
    ]);
    expect(LAB_SERVICES[1].description).toMatch(/Drawing Read Analysis Write/i);
  });

  it('leaks zero private hostnames, subnets, backup vendors, or auth-gated URLs', () => {
    const serialized = JSON.stringify({
      DIAGRAM_NODES,
      DIAGRAM_EDGES,
      TRAFFIC_FLOWS,
      HARDWARE_NODES,
      LAB_SERVICES,
    });
    expect(serialized).not.toMatch(/jaewook\.me/i);
    expect(serialized).not.toMatch(/172\.22\.|192\.168\./);
    expect(serialized).not.toMatch(/backblaze|rclone|\bb2:/i);
    expect(serialized).not.toMatch(
      /(auth|llm|aigateway|virt|remote|securityhub|code-review|storage|nginx|dns|omlx|ha)\.jaewook\.dev/i
    );
  });

  it('returns null safely for unknown inspectable IDs', () => {
    expect(findInspectableById(null)).toBeNull();
    expect(findInspectableById('aegis')).toBeNull();
    expect(findInspectableById('ai-gateway')?.id).toBe('ai-gateway');
  });
});
