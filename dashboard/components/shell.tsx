import { useEffect, useState, type ReactNode } from "react";
import { CrumbsSlot } from "./crumbs";
import { Link, useLocation } from "wouter";
import { Button, Sidebar, useSidebar } from "@cloudflare/kumo";
import {
  ArchiveBoxIcon,
  ArrowsSplitIcon,
  ChartLineIcon,
  CodeIcon,
  CpuIcon,
  CubeIcon,
  DatabaseIcon,
  FilmStripIcon,
  GitBranchIcon,
  GlobeHemisphereWestIcon,
  HammerIcon,
  HardDrivesIcon,
  ShippingContainerIcon,
  HouseIcon,
  KeyIcon,
  ListIcon,
  ListMagnifyingGlassIcon,
  PackageIcon,
  PlugsConnectedIcon,
  SignOutIcon,
  StackIcon,
  TreeStructureIcon,
} from "@phosphor-icons/react";
import { useRecordVisits } from "./recents";
import { api, type User } from "../api";
import { notifyError } from "../lib";
import { Logo } from "./logo";

// The top bar: the page's breadcrumbs (PageHeader puts them in slot) and,
// on small screens where the sidebar is a drawer, the button that opens it.
// On a wide screen without breadcrumbs it takes no room.
function TopBar({ slot }: { slot: (el: HTMLElement | null) => void }) {
  const { isMobile, toggleSidebar, setOpenMobile } = useSidebar();
  const [location] = useLocation();
  // Close the drawer after navigating.
  useEffect(() => setOpenMobile(false), [location, setOpenMobile]);
  return (
    <div
      className={`sticky top-0 z-10 flex min-h-12 items-center gap-2 border-b border-kumo-line bg-kumo-base px-2 py-1.5 md:px-6 ${isMobile ? "" : "has-[[data-crumbs]:empty]:hidden"}`}
    >
      {isMobile && (
        <>
          <Button variant="ghost" shape="square" icon={ListIcon} aria-label="Open navigation" onClick={toggleSidebar} />
          <Link href="/" className="flex shrink-0 items-center gap-2 font-semibold text-kumo-default">
            <Logo size={20} />
            Homeflare
          </Link>
        </>
      )}
      <div
        ref={slot}
        data-crumbs
        className={`flex min-w-0 flex-1 items-center overflow-x-auto whitespace-nowrap text-sm [scrollbar-width:none] ${
          // On a phone, a divider between the name and the breadcrumbs.
          isMobile ? "[&:not(:empty)]:before:mr-2 [&:not(:empty)]:before:h-5 [&:not(:empty)]:before:shrink-0 [&:not(:empty)]:before:border-l [&:not(:empty)]:before:border-kumo-line [&:not(:empty)]:before:content-['']" : ""
        }`}
      />
    </div>
  );
}

export function Shell(props: {
  user: User;
  domain: string;
  version: string;
  onLogout: () => void;
  children: ReactNode;
}) {
  const [location, navigate] = useLocation();
  const [crumbs, setCrumbs] = useState<HTMLElement | null>(null);
  const is = (prefix: string) =>
    location === prefix || location.startsWith(prefix + "/");
  useRecordVisits(location);

  const logout = async () => {
    try {
      await api.logout();
      props.onLogout();
    } catch (e) {
      notifyError(e, "Couldn't sign out");
    }
  };

  return (
    <Sidebar.Provider defaultOpen className="h-full min-h-0">
      <Sidebar>
        <Sidebar.Header>
          <div className="flex items-center gap-2 px-2 py-1">
            <Logo size={22} />
            <span className="truncate font-semibold text-kumo-default">
              Homeflare
            </span>
          </div>
        </Sidebar.Header>
        <Sidebar.Content>
          <Sidebar.Group>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={HouseIcon}
                active={location === "/"}
                onClick={() => navigate("/")}
              >
                Account home
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Observability</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={ListMagnifyingGlassIcon}
                active={is("/logs")}
                onClick={() => navigate("/logs")}
              >
                Logs
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={ChartLineIcon}
                active={is("/analytics")}
                onClick={() => navigate("/analytics")}
              >
                Analytics
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={CpuIcon}
                active={is("/processes")}
                onClick={() => navigate("/processes")}
              >
                Processes
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Compute</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={CodeIcon}
                active={is("/workers")}
                onClick={() => navigate("/workers")}
              >
                Workers
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={HammerIcon}
                active={is("/builds")}
                onClick={() => navigate("/builds")}
              >
                Builds
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={CubeIcon}
                active={is("/durable-objects")}
                onClick={() => navigate("/durable-objects")}
              >
                Durable Objects
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={StackIcon}
                active={is("/queues")}
                onClick={() => navigate("/queues")}
              >
                Queues
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={ShippingContainerIcon}
                active={is("/containers")}
                onClick={() => navigate("/containers")}
              >
                Containers
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Media</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={FilmStripIcon}
                active={is("/media")}
                onClick={() => navigate("/media")}
              >
                Media Transformations
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Networking</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={GlobeHemisphereWestIcon}
                active={is("/domains")}
                onClick={() => navigate("/domains")}
              >
                Domains
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={TreeStructureIcon}
                active={is("/dns")}
                onClick={() => navigate("/dns")}
              >
                DNS
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={PlugsConnectedIcon}
                active={is("/services")}
                onClick={() => navigate("/services")}
              >
                Services
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={ArrowsSplitIcon}
                active={is("/routes")}
                onClick={() => navigate("/routes")}
              >
                Routes
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Storage and databases</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={DatabaseIcon}
                active={is("/d1")}
                onClick={() => navigate("/d1")}
              >
                D1 SQL databases
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={PackageIcon}
                active={is("/r2")}
                onClick={() => navigate("/r2")}
              >
                R2 object storage
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={ArchiveBoxIcon}
                active={is("/s3")}
                onClick={() => navigate("/s3")}
              >
                S3 storage
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={HardDrivesIcon}
                active={is("/storage")}
                onClick={() => navigate("/storage")}
              >
                Fleet storage
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Sidebar.Group>
            <Sidebar.GroupLabel>Manage account</Sidebar.GroupLabel>
            <Sidebar.Menu>
              <Sidebar.MenuButton
                icon={GitBranchIcon}
                active={is("/git-accounts")}
                onClick={() => navigate("/git-accounts")}
              >
                Git accounts
              </Sidebar.MenuButton>
              <Sidebar.MenuButton
                icon={KeyIcon}
                active={is("/tokens")}
                onClick={() => navigate("/tokens")}
              >
                API Tokens
              </Sidebar.MenuButton>
            </Sidebar.Menu>
          </Sidebar.Group>
        </Sidebar.Content>
        <Sidebar.Footer>
          <div className="flex items-center justify-between gap-2 px-2 py-1">
            <div className="min-w-0">
              <div className="truncate text-sm text-kumo-default">
                {props.user.username}
              </div>
              <div className="truncate text-xs text-kumo-subtle">
                {props.domain}
              </div>
              <Version version={props.version} />
            </div>
            <Button
              variant="ghost"
              size="sm"
              shape="square"
              icon={SignOutIcon}
              aria-label="Sign out"
              onClick={logout}
            />
          </div>
        </Sidebar.Footer>
      </Sidebar>
      <main className="min-h-0 min-w-0 flex-1 overflow-y-auto bg-kumo-canvas">
        <TopBar slot={setCrumbs} />
        <div className="mx-auto max-w-6xl px-4 pb-6 pt-4 md:px-6 md:pb-8 md:pt-6">
          <CrumbsSlot.Provider value={crumbs}>{props.children}</CrumbsSlot.Provider>
        </div>
      </main>
    </Sidebar.Provider>
  );
}

// The version, linking to the About page (the version and the changelog).
function Version(props: { version: string }) {
  const label = `Homeflare ${props.version}`;
  return (
    <div className="truncate text-xs text-kumo-subtle" title={label}>
      <Link className="hover:underline" href="/about">
        {label}
      </Link>
    </div>
  );
}
