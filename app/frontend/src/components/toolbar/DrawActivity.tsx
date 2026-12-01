import type { MouseEvent } from 'react';
import { Check, Loader2, Pause, Timer, X } from 'lucide-react';
import { useShallow } from 'zustand/react/shallow';
import { useUIStore } from '../../store';
import { canvasCommands } from '../../runtime/bridge';
import { countLabel, formatCount } from '../../lib/format';
import { useCountdown } from '../../hooks/useCountdown';
import type { DrawWait } from '../../types';

/**
 * Draw queue activity, shown as a strip at the top of the toolbar. It opens and
 * closes by animating its height so the rest of the toolbar never jumps.
 */
export function DrawActivity() {
    const { queued, inFlight, awaiting, waitingFor, resumeAt, limit } = useUIStore(
        useShallow((s) => ({
            queued: s.draw.queued,
            inFlight: s.draw.inFlight,
            awaiting: s.draw.awaiting,
            waitingFor: s.draw.waitingFor,
            resumeAt: s.draw.resumeAt,
            limit: s.draw.limit,
        })),
    );
    const seconds = useCountdown(resumeAt);
    const sending = queued + inFlight;
    const visible = sending + awaiting > 0 || waitingFor !== null;

    let icon;
    let tone;
    let label;
    const details: string[] = [];
    if (waitingFor !== null) {
        const wait = waitMessage(waitingFor, limit, seconds);
        icon = waitingFor === 'limit' ? <Timer size={14} aria-hidden="true" /> : <Pause size={14} aria-hidden="true" />;
        tone = 'font-medium text-amber-300';
        label = wait.label;
        if (wait.eta) details.push(wait.eta);
        if (sending > 0) details.push(`${formatCount(sending)} en file`);
    } else if (sending > 0) {
        icon = <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />;
        tone = 'text-gray-100';
        label = `Envoi de ${countLabel(sending, 'pixel')}…`;
    } else if (awaiting > 0) {
        icon = <Loader2 size={14} className="animate-spin text-indigo-300" aria-hidden="true" />;
        tone = 'text-gray-100';
        label = `${formatCount(awaiting)} en attente de confirmation`;
    } else {
        // Shown only while the strip collapses
        icon = <Check size={14} aria-hidden="true" />;
        tone = 'text-emerald-300';
        label = 'Envoyé';
    }
    if (awaiting > 0 && (sending > 0 || waitingFor !== null)) details.push(`${formatCount(awaiting)} à confirmer`);

    const cancel = (e: MouseEvent<HTMLButtonElement>) => {
        // The button hides once the queue is empty: keep keyboard focus in the toolbar
        e.currentTarget.closest('section')?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus();
        canvasCommands.cancelQueuedDraws();
    };

    // One line of fixed height, the button pinned right with its place kept while hidden:
    // the counts change several times per second and nothing must move under the pointer
    return (
        <div
            inert={!visible}
            className={
                'grid transition-[grid-template-rows,opacity] duration-200 ease-out ' +
                (visible ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')
            }
        >
            <div className="min-h-0 overflow-hidden">
                <div className="mb-2 grid h-8 grid-cols-[minmax(0,1fr)_auto] items-center gap-3 border-b border-gray-700/70 px-2 pb-2 text-xs tabular-nums">
                    <p className={`flex min-w-0 items-center gap-1.5 overflow-hidden ${tone}`}>
                        <span className="shrink-0">{icon}</span>
                        <span className="min-w-0 truncate">{label}</span>
                        {details.length > 0 && (
                            <span className="shrink-0 font-normal whitespace-nowrap text-gray-300">· {details.join(' · ')}</span>
                        )}
                    </p>
                    <button
                        type="button"
                        onClick={cancel}
                        disabled={queued === 0}
                        title="Annuler la file"
                        className={
                            'inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 font-medium whitespace-nowrap text-red-300 underline-offset-2 transition-colors hover:bg-red-500/15 hover:text-red-200 hover:underline ' +
                            (queued === 0 ? 'invisible' : '')
                        }
                    >
                        {/* Icon only on phones: the line keeps room for the reason and the counts */}
                        <X size={14} aria-hidden="true" className="sm:hidden" />
                        <span className="max-sm:sr-only">Annuler la file</span>
                    </button>
                </div>
            </div>
        </div>
    );
}

function waitMessage(waitingFor: DrawWait, limit: number, seconds: number): { label: string; eta?: string } {
    const eta = (what: string) => (seconds > 0 ? `${what} dans ${seconds} s` : undefined);
    switch (waitingFor) {
        case 'pause':
            return { label: 'Dessin en pause' };
        case 'limit':
            if (limit === 0) return { label: 'Dessin bloqué par un administrateur' };
            return { label: `Limite de ${countLabel(limit, 'pixel')} par minute`, eta: eta('reprise') };
        case 'busy':
            return { label: 'Serveur occupé', eta: eta('nouvel essai') };
        case 'offline':
            return { label: 'Hors ligne' };
        case 'session':
            return { label: 'Reconnexion nécessaire' };
    }
}
