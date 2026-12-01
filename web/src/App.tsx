import { useState } from 'react';
import { ArchitectureDiagram } from './components/ArchitectureDiagram';
import { Footer } from './components/Footer';
import { HardwareSection } from './components/HardwareSection';
import { Hero } from './components/Hero';
import { LabServicesSection } from './components/LabServicesSection';

export function App() {
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);

  return (
    <div className="min-h-screen text-[#1D1D1F]">
      <Hero />
      <main>
        <ArchitectureDiagram selectedId={selectedNodeId} onSelectId={setSelectedNodeId} />
        <HardwareSection onFocusNode={setSelectedNodeId} />
        <LabServicesSection />
      </main>
      <Footer />
    </div>
  );
}
