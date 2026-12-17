export interface User {
  id: string
  username: string
  email?: string
  display_name: string
  avatar_url: string
  /** Whether the account has proved its e-mail address (local registrations start unverified). */
  is_email_verified?: boolean
  /** Whether the account has a local password (Google-only accounts do not). */
  has_password?: boolean
}

export type ListType = 'movie' | 'show'
export type Privacy = 'private' | 'shared' | 'public'
export type Role = 'owner' | 'editor' | 'viewer'

export interface WatchlistSummary {
  id: string
  owner_id: string
  title: string
  description: string
  privacy: Privacy
  type: ListType
  role: Role
  item_count: number
  share_token?: string
}

export interface Genre {
  id: number
  name: string
}

export interface Movie {
  id: number
  tmdb_id: number
  title: string
  overview: string
  tagline?: string
  poster_path: string
  release_date: string
  runtime?: number
  vote_average?: number
  actors?: string[]
  genres?: Genre[]
}

export interface Season {
  id: number
  season_number: number
  title: string
}

export interface Show {
  id: number
  tmdb_id?: number
  name: string
  overview: string
  actors?: string[]
  genres?: Genre[]
  seasons?: Season[]
}

// Path segment used by the API and the app's routes.
export type TitleKind = 'movies' | 'shows'

export interface WatchlistItem {
  id: string
  item_type: ListType
  position: number
  notes: string
  movie?: Movie
  show?: Show
}

export interface WatchlistPage {
  watchlists: WatchlistSummary[]
  page: number
  per_page: number
  total: number
}

export interface WatchlistDetail extends WatchlistSummary {
  items: WatchlistItem[]
}

// A TMDB search hit: movies carry "title", shows carry "name".
export interface SearchResult {
  id: number
  media_type: 'movie' | 'tv'
  title?: string
  name?: string
  overview: string
  poster_path: string
  release_date?: string
  first_air_date?: string
}

export interface SearchResponse {
  page: number
  total_pages: number
  total_results: number
  results: SearchResult[]
}

export interface Author {
  id: string
  display_name: string
  avatar_url?: string
}

export interface Review {
  id: string
  rating: number
  title: string
  content: string
  author: Author
  created_at: string
  updated_at: string
  movie?: Movie
  show?: Show
}

export interface ReviewInput {
  rating: number
  title?: string
  content?: string
}

export interface ReviewPage {
  reviews: Review[]
  summary?: { count: number; average: number }
  page: number
  per_page: number
  total: number
}

export type WatchStatus = 'plan_to_watch' | 'watching' | 'completed' | 'dropped'

export interface Progress {
  status: WatchStatus
  last_season_num: number
  last_episode_num: number
}

export interface ProgressInput {
  status: WatchStatus
  last_season_num?: number
  last_episode_num?: number
}

export interface NextEpisode {
  season_number: number
  episode_number: number
  title: string
  air_date?: string
}

export interface Person {
  id: string
  display_name: string
  avatar_url?: string
}

export type MemberRole = 'editor' | 'viewer'

export interface Member extends Person {
  role: Role
  status: 'pending' | 'accepted'
}

export interface Members {
  owner: Member
  members: Member[]
  pending?: Member[]
}

export interface Invite {
  id: string
  watchlist_id: string
  watchlist_title: string
  role: MemberRole
  invited_by?: Person
}

export type NotificationType = 'watchlist_invite' | 'item_added' | 'invite_accepted' | 'friend_request' | 'friend_accepted'

export interface AppNotification {
  id: string
  type: NotificationType
  message: string
  is_read: boolean
  link_url?: string
  actor: Person
  created_at: string
}

export interface NotificationPage {
  notifications: AppNotification[]
  unread_count: number
  page: number
  per_page: number
  total: number
}

export interface FriendEntry {
  id: string
  user: Person
  status: 'pending' | 'accepted'
  created_at: string
}

export interface FriendPage {
  friends: FriendEntry[]
  page: number
  per_page: number
  total: number
}

export interface FriendRequests {
  incoming: FriendEntry[]
  outgoing: FriendEntry[]
  page: number
  per_page: number
  total: number
}

export interface ProgressEntry extends Progress {
  item_type: ListType
  movie?: Movie
  show?: Show
}

export interface ProgressPage {
  progress: ProgressEntry[]
  page: number
  per_page: number
  total: number
}

// Watchlist export payload (format version 1) and the per-list import result.
export interface ExportItem {
  tmdb_id: number
  notes: string
}

export interface ExportList {
  title: string
  description: string
  type: ListType
  items: ExportItem[]
}

export interface WatchlistExport {
  version: number
  watchlists: ExportList[]
}

export interface ImportResult {
  title: string
  items: number
  skipped: number
}
