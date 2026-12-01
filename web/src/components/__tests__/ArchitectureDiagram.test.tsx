import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { ArchitectureDiagram } from '../ArchitectureDiagram';

describe('ArchitectureDiagram', () => {
  it('renders flow filters, AI Gateway, and omits Aegis and secondary tools', () => {
    render(<ArchitectureDiagram selectedId={null} onSelectId={vi.fn()} />);
    expect(screen.getByRole('button', { name: /Local AI Inference/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /AI Gateway/i })).toBeInTheDocument();
    expect(screen.queryByText(/Aegis/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Guacamole|Portainer|Gerrit|SearXNG/i)).not.toBeInTheDocument();
  });

  it('highlights active flow nodes and dims unrelated nodes when a flow filter is clicked', () => {
    render(<ArchitectureDiagram selectedId={null} onSelectId={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Local AI Inference/i }));
    expect(screen.getByTestId('diagram-node-atlas')).toHaveAttribute('data-dimmed', 'false');
    expect(screen.getByTestId('diagram-node-nas')).toHaveAttribute('data-dimmed', 'true');
  });

  it('inspects AI Gateway on click and resets selection on Escape', () => {
    const onSelectId = vi.fn();
    const { rerender } = render(<ArchitectureDiagram selectedId={null} onSelectId={onSelectId} />);
    fireEvent.click(screen.getByRole('button', { name: /AI Gateway/i }));
    expect(onSelectId).toHaveBeenCalledWith('ai-gateway');

    rerender(<ArchitectureDiagram selectedId="ai-gateway" onSelectId={onSelectId} />);
    expect(screen.getByTestId('field-note-inspector')).toHaveTextContent(/LiteLLM/i);
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onSelectId).toHaveBeenCalledWith(null);
  });

  it('un-dims a parent node when it or one of its components is selected under an excluding flow filter', () => {
    const { rerender } = render(<ArchitectureDiagram selectedId={null} onSelectId={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: /Local AI Inference/i }));
    expect(screen.getByTestId('diagram-node-nas')).toHaveAttribute('data-dimmed', 'true');

    rerender(<ArchitectureDiagram selectedId="nas-storage" onSelectId={vi.fn()} />);
    expect(screen.getByTestId('diagram-node-nas')).toHaveAttribute('data-dimmed', 'false');
  });

  it('uses valid button phrasing content, exposes aria-pressed on host buttons, and announces Field Note flows', () => {
    const { container } = render(<ArchitectureDiagram selectedId="axis" onSelectId={vi.fn()} />);
    expect(container.querySelector('button div')).toBeNull();

    const axisHostBtn = screen.getByRole('button', { name: /^Axis/i });
    expect(axisHostBtn).toHaveAttribute('aria-pressed', 'true');

    const inspector = screen.getByTestId('field-note-inspector');
    expect(inspector).toHaveAttribute('aria-live', 'polite');
    expect(inspector).toHaveTextContent(/Local AI Inference/i);
  });

  it('renders bidirectional arrowheads when Security & Monitoring flow is active', () => {
    render(<ArchitectureDiagram selectedId={null} onSelectId={vi.fn()} />);
    expect(screen.queryByTestId('edge-axis-atlas-left-arrow')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Security & Monitoring/i }));
    expect(screen.getByTestId('edge-axis-atlas-left-arrow')).toBeInTheDocument();
  });

  it('deselects on second click and restores focus to heading on Clear (Esc)', () => {
    const onSelectId = vi.fn();
    render(<ArchitectureDiagram selectedId="ai-gateway" onSelectId={onSelectId} />);

    fireEvent.click(screen.getByRole('button', { name: /AI Gateway/i }));
    expect(onSelectId).toHaveBeenCalledWith(null);

    fireEvent.click(screen.getByRole('button', { name: /Clear \(Esc\)/i }));
    expect(document.activeElement).toBe(document.getElementById('architecture-heading'));
  });
});
