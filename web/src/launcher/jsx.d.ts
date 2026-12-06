import type { DetailedHTMLProps, HTMLAttributes } from "react";

export interface OllinAppLauncherAttributes extends DetailedHTMLProps<HTMLAttributes<HTMLElement>, HTMLElement> {
  theme?: "auto" | "light" | "dark";
  "core-url"?: string;
}

declare module "react" {
  namespace JSX {
    interface IntrinsicElements {
      "ollin-app-launcher": OllinAppLauncherAttributes;
    }
  }
}
