import { LAB_SERVICES } from '../data/labServices';
import { SketchBox } from './SketchBox';
import { LabServiceThumbnail } from './SketchIllustrations';

export function LabServicesSection() {
  return (
    <section
      id="lab-services"
      aria-labelledby="lab-services-heading"
      className="mx-auto max-w-6xl px-5 py-12 sm:px-8 sm:py-16"
    >
      <div>
        <h2
          id="lab-services-heading"
          className="inline-block text-3xl font-extrabold tracking-tight text-[#1D1D1F] sm:text-4xl"
        >
          Lab Services
          <svg
            viewBox="0 0 180 12"
            fill="none"
            className="mt-1 h-2.5 w-40 text-[#0071E3]"
            aria-hidden="true"
          >
            <path
              d="M 2 7 C 46 3, 128 3, 178 8"
              stroke="currentColor"
              strokeWidth="2.4"
              strokeLinecap="round"
            />
          </svg>
        </h2>
        <p className="mt-2 max-w-2xl text-sm text-[#6E6E73] sm:text-base">
          Public services and websites served through NAL&apos;s ingress gateway, separate from
          private internal lab components.
        </p>
      </div>

      <div className="mt-8 grid grid-cols-1 gap-6 md:grid-cols-2">
        {LAB_SERVICES.map((service, idx) => (
          <SketchBox
            key={service.id}
            seed={801 + idx * 23}
            stroke="#1D1D1F"
            fill="#FFFFFF"
            strokeWidth={1.55}
            roughness={1.2}
            radius={18}
            className="h-full"
            contentClassName="flex h-full flex-col gap-5 p-5 sm:flex-row sm:items-stretch"
          >
            <LabServiceThumbnail kind={service.thumbnail} />

            <div className="flex flex-1 flex-col justify-between">
              <div>
                <span className="font-mono-spec text-[11px] font-medium text-[#6E6E73]">
                  {service.category}
                </span>
                <h3 className="mt-0.5 text-xl font-bold text-[#1D1D1F]">{service.name}</h3>
                <p className="mt-1.5 text-sm leading-relaxed text-[#6E6E73]">
                  {service.description}
                </p>
                <div className="font-mono-spec mt-2 text-xs text-[#6E6E73]">
                  {service.displayUrl}
                </div>
              </div>

              <div className="mt-4">
                <a
                  href={service.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`${service.ctaLabel} — ${service.name}`}
                  className="inline-flex items-center gap-1.5 rounded-full bg-[#0071E3] px-4 py-2 text-xs font-semibold text-white shadow-xs transition-colors hover:bg-[#005BB5] focus:outline-none focus-visible:ring-2 focus-visible:ring-[#0071E3] focus-visible:ring-offset-2"
                >
                  <span>{service.ctaLabel}</span>
                  <span aria-hidden="true">↗</span>
                </a>
              </div>
            </div>
          </SketchBox>
        ))}
      </div>
    </section>
  );
}
