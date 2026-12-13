import { useEffect, useState, type ReactNode } from "react";
import { CrumbsSlot } from "./crumbs";
import { Link, useLocation } from "wouter";
import { Button, DropdownMenu, Sidebar, useSidebar } from "@cloudflare/kumo";
import {
  ArchiveBoxIcon,
  ArrowsSplitIcon,
  ChartLineIcon,
  CodeIcon,
  CpuIcon,
  CubeIcon,
  PlugIcon,
  SparkleIcon,
  BrowserIcon,
  DatabaseIcon,
  FilmStripIcon,
  GitBranchIcon,
  GlobeHemisphereWestIcon,
  HammerIcon,
  HardDrivesIcon,
  ShippingContainerIcon,
  FlowArrowIcon,
  HouseIcon,
  InfoIcon,
  KeyIcon,
  RobotIcon,
  ListIcon,
  ListMagnifyingGlassIcon,
  PackageIcon,
  PlugsConnectedIcon,
  SignOutIcon,
  StackIcon,
  TreeStructureIcon,
  type Icon, CirclesThreeIcon, GaugeIcon, WebhooksLogoIcon } from "@phosphor-icons/react";
import { useRecordVisits } from "./recents";
import { api, type User } from "../api";
import { notifyError } from "../lib";
import { Logo } from "./logo";

// The top bar: the page's breadcrumbs (PageHeader puts them in slot) and,
// on small screens where the sidebar is a drawer, the button that opens it.
// On a wide screen without breadcrumbs it takes no room.
function TopBar({ slot, menu }: { slot: (el: HTMLElement | null) => void; menu: ReactNode }) {
  const { isMobile, toggleSidebar, setOpenMobile } = useSidebar();
  const [location] = useLocation();
  // Close the drawer after navigating.
  useEffect(() => setOpenMobile(false), [location, setOpenMobile]);
  return (
    <div
      className={`sticky top-0 z-10 flex min-h-12 items-center gap-2 border-b border-kumo-line bg-kumo-base px-2 py-1.5 md:px-6`}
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
      {menu}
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
  const [location] = useLocation();
  const [crumbs, setCrumbs] = useState<HTMLElement | null>(null);
  useRecordVisits(location);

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
              <Item icon={HouseIcon} to="/" exact>Home</Item>
            </Sidebar.Menu>
          </Sidebar.Group>
          <Group label="Observability">
            <Item icon={ListMagnifyingGlassIcon} to="/logs">Logs</Item>
            <Item icon={ChartLineIcon} to="/analytics">Analytics</Item>
            <Item icon={GaugeIcon} to="/usage">Usage</Item>
          </Group>
          <Group label="Workers">
            <Item icon={CodeIcon} to="/workers">Workers</Item>
            <Item icon={CirclesThreeIcon} to="/pools">Pools</Item>
            <Item icon={HammerIcon} to="/builds">Builds</Item>
            <Item icon={StackIcon} to="/queues">Queues</Item>
            <Item icon={FlowArrowIcon} to="/workflows">Workflows</Item>
            <Item icon={CubeIcon} to="/durable-objects">Durable Objects</Item>
            <Item icon={PlugIcon} to="/bindings">Bindings</Item>
            <Item icon={SparkleIcon} to="/ai">Workers AI</Item>
            <Item icon={BrowserIcon} to="/browser">Browser Rendering</Item>
          </Group>
          <Group label="Worker data">
            <Item icon={DatabaseIcon} to="/d1">D1 databases</Item>
            <Item icon={PackageIcon} to="/r2">R2 buckets</Item>
            <Item icon={KeyIcon} to="/kv">KV namespaces</Item>
            <Item icon={HardDrivesIcon} to="/storage">Fleet storage</Item>
            <Item icon={FilmStripIcon} to="/media">Media</Item>
          </Group>
          <Group label="Network">
            <Item icon={GlobeHemisphereWestIcon} to="/domains">Domains</Item>
            <Item icon={TreeStructureIcon} to="/dns">DNS</Item>
            <Item icon={ArrowsSplitIcon} to="/routes">Routes</Item>
            <Item icon={PlugsConnectedIcon} to="/services">Services</Item>
          </Group>
          <Group label="This machine">
            <Item icon={CubeIcon} to="/pods">Pods</Item>
            <Item icon={CpuIcon} to="/processes">Processes</Item>
            <Item icon={HardDrivesIcon} to="/disk">Disk usage</Item>
            <Item icon={ShippingContainerIcon} to="/containers">Containers</Item>
            <Item icon={ArchiveBoxIcon} to="/s3">S3 buckets</Item>
          </Group>
        </Sidebar.Content>
      </Sidebar>
      <main className="min-h-0 min-w-0 flex-1 overflow-y-auto bg-kumo-canvas">
        <TopBar slot={setCrumbs} menu={<UserMenu {...props} />} />
        <div className="mx-auto max-w-6xl px-4 pb-6 pt-4 md:px-6 md:pb-8 md:pt-6">
          <CrumbsSlot.Provider value={crumbs}>{props.children}</CrumbsSlot.Provider>
        </div>
      </main>
    </Sidebar.Provider>
  );
}

// A sidebar group under a label.
function Group(props: { label: string; children: ReactNode }) {
  return (
    <Sidebar.Group>
      <Sidebar.GroupLabel>{props.label}</Sidebar.GroupLabel>
      <Sidebar.Menu>{props.children}</Sidebar.Menu>
    </Sidebar.Group>
  );
}

function Item(props: { icon: Icon; to: string; exact?: boolean; children: ReactNode }) {
  const [location, navigate] = useLocation();
  const active = props.exact
    ? location === props.to
    : location === props.to || location.startsWith(props.to + "/");
  return (
    <Sidebar.MenuButton icon={props.icon} active={active} onClick={() => navigate(props.to)}>
      {props.children}
    </Sidebar.MenuButton>
  );
}

// Top right: who's signed in, the account's settings, the version and sign out.
function UserMenu(props: { user: User; domain: string; version: string; onLogout: () => void }) {
  const [, navigate] = useLocation();
  const logout = async () => {
    try {
      await api.logout();
      props.onLogout();
    } catch (e) {
      notifyError(e, "Couldn't sign out");
    }
  };
  const name = props.user.username;
  return (
    <DropdownMenu>
      <DropdownMenu.Trigger
        aria-label="Account"
        className="ml-auto flex size-8 shrink-0 items-center justify-center rounded-full bg-(--hf-accent)/20 text-sm font-semibold uppercase text-(--hf-accent) ring ring-kumo-line hover:ring-(--hf-accent)"
      >
        {name.slice(0, 1)}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end" className="min-w-56">
        <div className="px-2 py-1.5">
          <div className="truncate text-sm font-medium text-kumo-default">{name}</div>
          <div className="truncate text-xs text-kumo-subtle">{props.domain}</div>
        </div>
        <DropdownMenu.Separator />
        <DropdownMenu.Item icon={GitBranchIcon} onClick={() => navigate("/git-accounts")}>
          Git accounts
        </DropdownMenu.Item>
        <DropdownMenu.Item icon={KeyIcon} onClick={() => navigate("/tokens")}>
          API tokens
        </DropdownMenu.Item>
        <DropdownMenu.Item icon={RobotIcon} onClick={() => navigate("/mcp")}>
          MCP server
        </DropdownMenu.Item>
        <DropdownMenu.Item icon={WebhooksLogoIcon} onClick={() => navigate("/webhooks")}>
          Webhooks
        </DropdownMenu.Item>
        <DropdownMenu.Item icon={CubeIcon} onClick={() => navigate("/system")}>
          Homeflare system
        </DropdownMenu.Item>
        <DropdownMenu.Item icon={InfoIcon} onClick={() => navigate("/about")}>
          About <span className="ml-auto pl-3 font-mono text-xs text-kumo-subtle">{props.version}</span>
        </DropdownMenu.Item>
        <DropdownMenu.Separator />
        <DropdownMenu.Item icon={SignOutIcon} variant="danger" onClick={logout}>
          Sign out
        </DropdownMenu.Item>
      </DropdownMenu.Content>
    </DropdownMenu>
  );
}
