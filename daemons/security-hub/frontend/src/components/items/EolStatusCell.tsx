import type React from 'react';
import type { ManagedItem } from '../../types';
import { Badge } from '../ui';

interface EolStatusCellProps {
  item: ManagedItem;
}

/**
 * Renders LTS / End-of-Life window status badges with hover tooltips.
 */
export const EolStatusCell: React.FC<EolStatusCellProps> = ({ item }) => {
  const eol = item.eol;

  if (eol?.status === 'expired') {
    const tooltipText =
      eol.message ||
      (eol.eol_date ? `End of Life reached on ${eol.eol_date}` : 'End of Life reached');
    return (
      <div className="tooltip-wrapper">
        <Badge tone="crit">✖ EoL Expired</Badge>
        <div className="tooltip-box">{tooltipText}</div>
      </div>
    );
  }

  if (eol?.status === 'expiring_soon') {
    const daysRemaining = eol.days_remaining ?? 0;
    const tooltipText =
      eol.message || `End of Life scheduled in ${daysRemaining}d (${eol.eol_date || 'soon'})`;
    return (
      <div className="tooltip-wrapper">
        <Badge tone="warn">⚠ EoL in {daysRemaining}d</Badge>
        <div className="tooltip-box">{tooltipText}</div>
      </div>
    );
  }

  if (eol?.status === 'supported') {
    if (eol.eol_date) {
      return (
        <div className="tooltip-wrapper">
          <Badge tone="ok">Supported</Badge>
          <div className="tooltip-box">Supported until {eol.eol_date}</div>
        </div>
      );
    }

    return <Badge tone="ok">Supported</Badge>;
  }

  const tooltipText = eol?.message || 'LTS / EoL status unavailable';
  return (
    <div className="tooltip-wrapper">
      <Badge tone="skip">N/A</Badge>
      <div className="tooltip-box">{tooltipText}</div>
    </div>
  );
};
