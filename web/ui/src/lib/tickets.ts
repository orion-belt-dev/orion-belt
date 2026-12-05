import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import type { TicketPolicy } from "./types";

/** The ticket policy every request form follows. Tickets are optional until it loads. */
export function useTicketPolicy() {
  return useQuery({
    queryKey: ["ticket-policy"],
    queryFn: () => api<TicketPolicy>("/ticket-policy"),
    staleTime: 60_000,
  });
}

/** Link for a ticket reference, or "" when the policy has no URL template. */
export function ticketUrl(policy: TicketPolicy | undefined, ref: string | undefined): string {
  if (!policy?.url_template || !ref) return "";
  return policy.url_template.split("{ticket}").join(encodeURIComponent(ref));
}
