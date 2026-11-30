import { PauseCircle } from 'lucide-react';
import { useUIStore } from '../store';
import { PAUSE_BANNER_ID } from './ui/ids';

/**
 * Shown to everyone while an admin pauses drawing (/admin pause). The live region
 * stays mounted (display: contents, no box) so screen readers announce the change.
 */
export function PauseBanner() {
    const paused = useUIStore((s) => s.paused);

    return (
        <div role="status" className="contents">
            {paused && (
                <div
                    id={PAUSE_BANNER_ID}
                    className="pointer-events-auto mx-auto flex w-full max-w-md animate-panel-in items-center gap-3 rounded-xl border border-amber-500/40 bg-amber-950/95 px-3 py-2.5 text-amber-100 shadow-xl shadow-black/30 backdrop-blur-md"
                >
                    <PauseCircle size={18} className="shrink-0 text-amber-300" aria-hidden="true" />
                    <div className="min-w-0 text-sm">
                        <p className="font-medium">Dessin en pause</p>
                        <p className="mt-0.5 text-xs text-amber-200/90">Un administrateur a mis la toile en pause. Vos pixels en attente partiront à la reprise.</p>
                    </div>
                </div>
            )}
        </div>
    );
}
