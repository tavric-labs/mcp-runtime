export type AdminSectionId = "overview" | "teams" | "operations" | "requests";

export type AdminSection = {
  id: AdminSectionId;
  label: string;
  group: string;
  description: string;
};

// One "Administration" group in the primary sidebar. Access control is deliberately not here: the backend serves
// /runtime/grants and /runtime/sessions to any authenticated principal, so it
// is a top-level workspace rather than an admin section.
export const ADMIN_SECTIONS: AdminSection[] = [
  {
    id: "overview",
    label: "Platform overview",
    group: "Administration",
    description: "Platform health and counts",
  },
  {
    id: "teams",
    label: "Teams",
    group: "Administration",
    description: "Teams and their members",
  },
  {
    id: "operations",
    label: "Operations",
    group: "Administration",
    description: "Users, audit log and image publishing",
  },
  {
    id: "requests",
    label: "Requests",
    group: "Administration",
    description: "Tool calls, policy decisions and traces",
  },
];

export function adminSection(id: string): AdminSection {
  return ADMIN_SECTIONS.find((section) => section.id === id) ?? ADMIN_SECTIONS[0];
}

export const ADMIN_GROUPS = ["Administration"];
