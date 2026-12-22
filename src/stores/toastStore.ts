import { create } from "zustand";

export type ToastTone = "info" | "error";

export interface ToastItem {
  id: number;
  message: string;
  tone: ToastTone;
}

interface ToastStoreState {
  items: ToastItem[];
  pushToast: (message: string, tone?: ToastTone) => void;
  dismissToast: (id: number) => void;
}

let nextToastId = 1;

/** Lightweight non-blocking toast notification store for desktop feedback. */
export const useToastStore = create<ToastStoreState>((set) => ({
  items: [],

  pushToast: (message, tone = "info") => {
    const id = nextToastId++;
    set((s) => ({
      items: [...s.items, { id, message, tone }],
    }));
    window.setTimeout(() => {
      set((s) => ({
        items: s.items.filter((item) => item.id !== id),
      }));
    }, 3200);
  },

  dismissToast: (id) =>
    set((s) => ({
      items: s.items.filter((item) => item.id !== id),
    })),
}));
